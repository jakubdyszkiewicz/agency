//go:build integration

package integration_test

import (
	"awf/internal/api"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/testcontainers/testcontainers-go"
	tc_exec "github.com/testcontainers/testcontainers-go/exec"
	"github.com/testcontainers/testcontainers-go/wait"
)

func TestIntegration(t *testing.T) { RegisterFailHandler(Fail); RunSpecs(t, "AWF integration suite") }

var image string
var _ = SynchronizedBeforeSuite(func() []byte {
	root, err := filepath.Abs("..")
	Expect(err).NotTo(HaveOccurred())
	tag := fmt.Sprintf("awf-integration:%d", time.Now().UnixNano())
	cmd := exec.Command("docker", "build", "-t", tag, root)
	output, err := cmd.CombinedOutput()
	Expect(err).NotTo(HaveOccurred(), string(output))
	return []byte(tag)
}, func(data []byte) { image = string(data) })
var _ = SynchronizedAfterSuite(func() {}, func() {
	cmd := exec.Command("docker", "image", "rm", image)
	output, err := cmd.CombinedOutput()
	Expect(err).NotTo(HaveOccurred(), string(output))
})

var _ = Describe("the CLI against a running server", func() {
	var container testcontainers.Container
	var ctx context.Context
	BeforeEach(func() {
		ctx = context.Background()
		var err error
		container, err = testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
			ContainerRequest: testcontainers.ContainerRequest{Image: image, WaitingFor: wait.ForLog("awf listening on").WithStartupTimeout(30 * time.Second)}, Started: true,
		})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { Expect(container.Terminate(context.Background())).To(Succeed()) })
	})
	run := func(args ...string) (int, string) {
		code, reader, err := container.Exec(ctx, append([]string{"awf"}, args...), tc_exec.Multiplexed())
		Expect(err).NotTo(HaveOccurred())
		output, err := io.ReadAll(reader)
		Expect(err).NotTo(HaveOccurred())
		return code, string(output)
	}
	command := func(args ...string) string {
		code, output := run(args...)
		Expect(code).To(Equal(0), output)
		return output
	}
	It("creates, shows and deletes a ticket", func() {
		var ticket api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "create", "--title", "Integration ticket", "-o", "json")), &ticket)).To(Succeed())
		Expect(ticket.Id).To(BeNumerically(">", 0))
		Expect(ticket.Title).To(Equal("Integration ticket"))
		id := strconv.FormatInt(ticket.Id, 10)
		Expect(command("ticket", "show", "-o", "json", id)).To(ContainSubstring("Integration ticket"))
		command("ticket", "delete", id)
		code, output := run("ticket", "show", id)
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("404"))
	})
	It("applies a workflow and transitions a ticket without an agent", func() {
		fixture, err := filepath.Abs("testdata/workflow.yaml")
		Expect(err).NotTo(HaveOccurred())
		Expect(container.CopyFileToContainer(ctx, fixture, "/tmp/workflow.yaml", 0644)).To(Succeed())
		var applied api.ApplyResult
		Expect(json.Unmarshal([]byte(command("apply", "-f", "/tmp/workflow.yaml", "-o", "json")), &applied)).To(Succeed())
		Expect(applied.Project).To(Equal("integration"))
		Expect(applied.Changed).To(BeTrue())
		var project api.Project
		Expect(json.Unmarshal([]byte(command("project", "show", "integration", "-o", "json")), &project)).To(Succeed())
		Expect(project.ApiVersion).To(Equal("awf/v1"))
		Expect(project.Kind).To(Equal("Project"))
		Expect(project.Spec.Workflows).To(HaveKey("feature"))
		var ticket api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "create", "--title", "Work", "--project", "integration", "--workflow", "feature", "-o", "json")), &ticket)).To(Succeed())
		Expect(ticket.Stage).To(HaveValue(Equal("backlog")))
		id := strconv.FormatInt(ticket.Id, 10)
		Expect(json.Unmarshal([]byte(command("ticket", "transition", "--to", "design", "-o", "json", id)), &ticket)).To(Succeed())
		Expect(ticket.Stage).To(HaveValue(Equal("design")))
		Expect(json.Unmarshal([]byte(command("ticket", "transition", "--to", "done", "-o", "json", id)), &ticket)).To(Succeed())
		Expect(ticket.Stage).To(HaveValue(Equal("done")))
	})
	apply := func(name string) {
		fixture, err := filepath.Abs("testdata/" + name + ".yaml")
		Expect(err).NotTo(HaveOccurred())
		Expect(container.CopyFileToContainer(ctx, fixture, "/tmp/"+name+".yaml", 0644)).To(Succeed())
		command("apply", "-f", "/tmp/"+name+".yaml")
	}
	create := func() string {
		var ticket api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "create", "--title", "Work", "--project", "integration", "--workflow", "feature", "-o", "json")), &ticket)).To(Succeed())
		return strconv.FormatInt(ticket.Id, 10)
	}
	It("stores the Paseo project key through apply and project show", func() {
		fixture, err := os.ReadFile("testdata/workflow.yaml")
		Expect(err).NotTo(HaveOccurred())
		withRuntime := strings.Replace(string(fixture), "spec:\n", "spec:\n  agentRuntime:\n    type: paseo\n    paseo:\n      projectKey: remote:github.com/example/project\n", 1)
		Expect(container.CopyToContainer(ctx, []byte(withRuntime), "/tmp/key.yaml", 0644)).To(Succeed())
		command("apply", "-f", "/tmp/key.yaml")
		var project api.Project
		Expect(json.Unmarshal([]byte(command("project", "show", "integration", "-o", "json")), &project)).To(Succeed())
		Expect(project.Spec.AgentRuntime).NotTo(BeNil())
		Expect(project.Spec.AgentRuntime.Paseo).NotTo(BeNil())
		Expect(project.Spec.AgentRuntime.Paseo.ProjectKey).To(Equal("remote:github.com/example/project"))
	})
	It("round-trips named agents and stage lists and keeps gates separate from checks", func() {
		apply("agents")
		var project api.Project
		Expect(json.Unmarshal([]byte(command("project", "show", "integration", "-o", "json")), &project)).To(Succeed())
		Expect(project.Spec.Agents).NotTo(BeNil())
		Expect(*project.Spec.Agents).To(HaveLen(2))
		developer := (*project.Spec.Agents)[0]
		Expect(developer.Name).To(Equal("developer"))
		Expect(developer.Provider.Kind).To(Equal(api.Codex))
		Expect(developer.Provider.Codex.Model).To(HaveValue(Equal("gpt-6.1")))
		stages := project.Spec.Workflows["feature"].Stages
		Expect(stages).To(HaveLen(3))
		Expect(stages[1].Name).To(Equal("design"))
		Expect(stages[1].Agent).To(HaveValue(Equal("developer")))
		id := create()
		command("ticket", "transition", "--to", "design", id)
		instructions := command("ticket", "instructions", id)
		Expect(instructions).To(ContainSubstring("Follow project conventions."))
		Expect(instructions).To(ContainSubstring("Design the change."))
		code, output := run("ticket", "transition", "--to", "done", "-o", "json", id)
		Expect(code).NotTo(Equal(0))
		var failure api.VerificationError
		Expect(json.NewDecoder(strings.NewReader(output)).Decode(&failure)).To(Succeed())
		Expect(failure.Verification.Status).To(Equal("waiting_for_human"))
		Expect(failure.Verification.Checks == nil || len(*failure.Verification.Checks) == 0).To(BeTrue())
		Expect(failure.Verification.Gates).NotTo(BeNil())
		Expect((*failure.Verification.Gates)[0].Name).To(Equal("acceptance"))
		command("ticket", "accept", id)
		command("ticket", "transition", "--to", "done", id)
	})

	It("rejects duplicate names and mismatched providers without replacing the project", func() {
		apply("agents")
		fixture, err := os.ReadFile("testdata/agents.yaml")
		Expect(err).NotTo(HaveOccurred())
		for _, invalid := range []string{
			strings.Replace(string(fixture), "  agents:", "  agents:\n    - name: developer\n      provider: {kind: codex, codex: {}}", 1),
			strings.Replace(string(fixture), "      stages:", "      stages:\n        - name: design", 1),
			strings.Replace(string(fixture), "agent: developer", "agent: missing", 1),
			strings.Replace(string(fixture), "kind: codex", "kind: claude", 1),
		} {
			Expect(container.CopyToContainer(ctx, []byte(invalid), "/tmp/invalid.yaml", 0644)).To(Succeed())
			code, _ := run("apply", "-f", "/tmp/invalid.yaml")
			Expect(code).NotTo(Equal(0))
		}
		Expect(command("project", "show", "integration")).To(ContainSubstring("gpt-6.1"))
	})

	It("atomically queues a named-agent switch and returns yield without destination work", func() {
		fixture, err := os.ReadFile("testdata/agents.yaml")
		Expect(err).NotTo(HaveOccurred())
		data := strings.Replace(string(fixture), "        - name: done", "        - name: verify\n          agent: reviewer\n          prompt: DESTINATION-ONLY-INSTRUCTIONS\n        - name: done", 1)
		data = strings.Replace(data, "          to: done", "          to: verify", 1)
		Expect(container.CopyToContainer(ctx, []byte(data), "/tmp/two-agents.yaml", 0644)).To(Succeed())
		command("apply", "-f", "/tmp/two-agents.yaml")
		id := create()
		command("ticket", "claim", id, "--host-id", "host", "--workspace-id", "workspace", "--agent-id", "developer-session")
		command("ticket", "transition", "--to", "design", id)
		// The gate still prevents both the stage change and runtime activation.
		code, _ := run("ticket", "transition", "--to", "verify", id)
		Expect(code).NotTo(Equal(0))
		command("ticket", "accept", id)
		var moved api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "transition", "--to", "verify", id, "-o", "json")), &moved)).To(Succeed())
		Expect(moved.NextAction).NotTo(BeNil())
		Expect(string(*moved.NextAction)).To(Equal("yield"))
		Expect(moved.Prompt).To(BeNil())
		Expect(moved.NextStages).To(BeNil())
		Expect(moved.Handoff).NotTo(BeNil())
		Expect(moved.Handoff.ToAgent).To(Equal("reviewer"))
		Expect(moved.Agent.Name).To(HaveValue(Equal("developer")))
		Expect(command("ticket", "show", id)).NotTo(ContainSubstring("DESTINATION-ONLY-INSTRUCTIONS"))
		Expect(container.Stop(ctx, nil)).To(Succeed())
		Expect(container.Start(ctx)).To(Succeed())
		var saved api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "show", id, "-o", "json")), &saved)).To(Succeed())
		Expect(saved.Stage).To(HaveValue(Equal("verify")))
		Expect(saved.Handoff.Id).To(Equal(moved.Handoff.Id))
	})

	It("provides instructions and rejects invalid ticket requests", func() {
		apply("workflow")
		id := create()
		command("ticket", "transition", "--to", "design", id)
		out := command("ticket", "instructions", id)
		Expect(out).To(ContainSubstring("Design the change"))
		Expect(out).To(ContainSubstring("done"))
		for _, args := range [][]string{
			{"ticket", "create", "--title", " "},
			{"ticket", "create", "--title", "No workflow", "--project", "integration"},
			{"ticket", "create", "--title", "Unknown", "--project", "integration", "--workflow", "missing"},
			{"ticket", "transition", "--to", "missing", id},
			{"project", "show", "missing"},
		} {
			code, _ := run(args...)
			Expect(code).NotTo(Equal(0), "%v", args)
		}
		var ticket api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "show", "-o", "json", id)), &ticket)).To(Succeed())
		Expect(ticket.Stage).To(HaveValue(Equal("design")))
	})
	It("uploads, lists, downloads and deletes attachments", func() {
		id := createStandalone(command)
		data := []byte("A report with binary content\x00and a newline\n")
		Expect(container.CopyToContainer(ctx, data, "/tmp/report.txt", 0644)).To(Succeed())
		var attachment api.Attachment
		Expect(json.Unmarshal([]byte(command("ticket", "attachment", "upload", id, "/tmp/report.txt", "--stage", "design", "--commit", "abc123", "-o", "json")), &attachment)).To(Succeed())
		Expect(attachment.Filename).To(Equal("report.txt"))
		Expect(attachment.Size).To(Equal(int64(len(data))))
		Expect(attachment.Stage).To(HaveValue(Equal("design")))
		Expect(attachment.Commit).To(HaveValue(Equal("abc123")))
		var list []api.Attachment
		Expect(json.Unmarshal([]byte(command("ticket", "attachment", "list", id, "-o", "json")), &list)).To(Succeed())
		Expect(list).To(HaveLen(1))
		Expect(list[0].Id).To(Equal(attachment.Id))
		aid := strconv.FormatInt(attachment.Id, 10)
		command("ticket", "attachment", "download", id, aid, "--file", "/tmp/download.txt")
		reader, err := container.CopyFileFromContainer(ctx, "/tmp/download.txt")
		Expect(err).NotTo(HaveOccurred())
		got, err := io.ReadAll(reader)
		Expect(err).NotTo(HaveOccurred())
		Expect(reader.Close()).To(Succeed())
		Expect(got).To(Equal(data))
		code, _ := run("ticket", "attachment", "download", id, aid, "--file", "/tmp/download.txt")
		Expect(code).NotTo(Equal(0))
		command("ticket", "attachment", "delete", id, aid)
		Expect(json.Unmarshal([]byte(command("ticket", "attachment", "list", id, "-o", "json")), &list)).To(Succeed())
		Expect(list).To(BeEmpty())
		code, _ = run("ticket", "attachment", "download", id, aid, "--file", "/tmp/missing.txt")
		Expect(code).NotTo(Equal(0))
	})
	It("archives only completed tickets and keeps their history across a server restart", func() {
		apply("workflow")
		id := create()
		code, _ := run("ticket", "archive", id)
		Expect(code).NotTo(Equal(0))
		command("ticket", "transition", "--to", "done", id)
		var result api.ArchiveResult
		Expect(json.Unmarshal([]byte(command("ticket", "archive", id, "-o", "json")), &result)).To(Succeed())
		Expect(result.Changed).To(BeTrue())
		Expect(result.Ticket.ArchivedAt).NotTo(BeNil())
		Expect(result.WorkspaceArchive.Status).To(Equal("not_linked"))
		Expect(container.Stop(ctx, nil)).To(Succeed())
		Expect(container.Start(ctx)).To(Succeed())
		Expect(json.Unmarshal([]byte(command("ticket", "archive", id, "-o", "json")), &result)).To(Succeed())
		Expect(result.Changed).To(BeFalse())
		Expect(result.Ticket.ArchivedAt).NotTo(BeNil())
		code, _ = run("ticket", "transition", "--to", "design", id)
		Expect(code).NotTo(Equal(0))
		Expect(command("ticket", "show", id)).To(ContainSubstring("archived_at"))
		Expect(command("project", "show", "integration")).To(ContainSubstring("feature"))
	})
	It("reapplies workflow changes and leaves the saved configuration intact after invalid input", func() {
		apply("workflow")
		id := create()
		fixture, err := os.ReadFile("testdata/workflow.yaml")
		Expect(err).NotTo(HaveOccurred())
		updated := strings.Replace(string(fixture), "Design the change.", "Write a detailed design.", 1)
		Expect(container.CopyToContainer(ctx, []byte(updated), "/tmp/updated.yaml", 0644)).To(Succeed())
		command("apply", "-f", "/tmp/updated.yaml")
		command("ticket", "transition", "--to", "design", id)
		Expect(command("ticket", "instructions", id)).To(ContainSubstring("Write a detailed design."))
		Expect(container.CopyToContainer(ctx, []byte("invalid: ["), "/tmp/invalid.yaml", 0644)).To(Succeed())
		code, _ := run("apply", "-f", "/tmp/invalid.yaml")
		Expect(code).NotTo(Equal(0))
		Expect(command("project", "show", "integration")).To(ContainSubstring("Write a detailed design."))
	})
	It("enforces declared routes when verification is configured", func() {
		apply("human")
		id := create()
		code, _ := run("ticket", "transition", "--to", "done", id)
		Expect(code).NotTo(Equal(0))
		var ticket api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "show", "-o", "json", id)), &ticket)).To(Succeed())
		Expect(ticket.Stage).To(HaveValue(Equal("backlog")))
		Expect(ticket.HumanGates == nil || len(*ticket.HumanGates) == 0).To(BeTrue())
		command("ticket", "transition", "--to", "design", id)
		code, _ = run("ticket", "accept", id)
		Expect(code).NotTo(Equal(0))
	})

	It("blocks for human approval and completes after acceptance", func() {
		apply("human")
		id := create()
		command("ticket", "transition", "--to", "design", id)
		code, output := run("ticket", "transition", "--to", "done", "-o", "json", id)
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("waiting_for_human"))
		var ticket api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "show", "-o", "json", id)), &ticket)).To(Succeed())
		Expect(ticket.Stage).To(HaveValue(Equal("design")))
		Expect(ticket.HumanGates).NotTo(BeNil())
		Expect(*ticket.HumanGates).To(HaveLen(1))
		Expect(container.Stop(ctx, nil)).To(Succeed())
		Expect(container.Start(ctx)).To(Succeed())
		gate := (*ticket.HumanGates)[0]
		Expect(gate.Status).To(Equal("pending"))
		code, _ = run("ticket", "transition", "--to", "done", id)
		Expect(code).NotTo(Equal(0))
		Expect(json.Unmarshal([]byte(command("ticket", "show", "-o", "json", id)), &ticket)).To(Succeed())
		Expect(ticket.HumanGates).NotTo(BeNil())
		Expect(*ticket.HumanGates).To(HaveLen(1))
		Expect((*ticket.HumanGates)[0].Id).To(Equal(gate.Id))
		var receipt api.Acceptance
		Expect(json.Unmarshal([]byte(command("ticket", "accept", "--approval", gate.Id, "-o", "json", id)), &receipt)).To(Succeed())
		Expect(receipt.Changed).To(BeTrue())
		Expect(receipt.Approval.Status).To(Equal("accepted"))
		Expect(json.Unmarshal([]byte(command("ticket", "accept", "--approval", gate.Id, "-o", "json", id)), &receipt)).To(Succeed())
		Expect(receipt.Changed).To(BeFalse())
		Expect(json.Unmarshal([]byte(command("ticket", "transition", "--to", "done", "-o", "json", id)), &ticket)).To(Succeed())
		Expect(ticket.Stage).To(HaveValue(Equal("done")))
	})

})

func createStandalone(command func(...string) string) string {
	var ticket api.Ticket
	Expect(json.Unmarshal([]byte(command("ticket", "create", "--title", "Attachment ticket", "-o", "json")), &ticket)).To(Succeed())
	return strconv.FormatInt(ticket.Id, 10)
}
