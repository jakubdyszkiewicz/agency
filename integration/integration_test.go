//go:build integration

package integration_test

import (
	"awf/internal/api"
	"awf/internal/auth"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/testcontainers/testcontainers-go"
	tc_exec "github.com/testcontainers/testcontainers-go/exec"
	"github.com/testcontainers/testcontainers-go/network"
	"github.com/testcontainers/testcontainers-go/wait"
)

func TestIntegration(t *testing.T) { RegisterFailHandler(Fail); RunSpecs(t, "AWF integration suite") }

type suiteState struct{ Image, AWFImage, Container, ContainerID, AWFContainer, AWFContainerID string }

var suite suiteState

// The mise integration task starts one disposable stack and gives each Ginkgo
// worker its identity. Tests only attach after checking the exact container ID.
var _ = BeforeSuite(func() {
	suite = suiteState{
		Image:          os.Getenv("AWF_INTEGRATION_IMAGE"),
		AWFImage:       os.Getenv("AWF_INTEGRATION_AWF_IMAGE"),
		Container:      os.Getenv("AWF_INTEGRATION_CONTAINER"),
		ContainerID:    os.Getenv("AWF_INTEGRATION_CONTAINER_ID"),
		AWFContainer:   os.Getenv("AWF_INTEGRATION_AWF_CONTAINER"),
		AWFContainerID: os.Getenv("AWF_INTEGRATION_AWF_CONTAINER_ID"),
	}
	Expect(suite.Image).NotTo(BeEmpty(), "run the suite with mise run integration")
	Expect(suite.AWFImage).NotTo(BeEmpty(), "run the suite with mise run integration")
	Expect(suite.Container).NotTo(BeEmpty(), "run the suite with mise run integration")
	Expect(suite.ContainerID).NotTo(BeEmpty(), "run the suite with mise run integration")
	Expect(suite.AWFContainer).NotTo(BeEmpty(), "run the suite with mise run integration")
	Expect(suite.AWFContainerID).NotTo(BeEmpty(), "run the suite with mise run integration")
})

var _ = Describe("the CLI against a running server", func() {
	var container testcontainers.Container
	var awfContainer testcontainers.Container
	var ctx context.Context
	var testDir, projectName, runtimeName, paseoProjectID, projectKey string
	var ticketIDs []string
	isolated := false
	BeforeEach(func() {
		ctx = context.Background()
		bytes := make([]byte, 8)
		_, err := rand.Read(bytes)
		Expect(err).NotTo(HaveOccurred())
		suffix := hex.EncodeToString(bytes)
		projectName, runtimeName = "integration-"+suffix, "runtime-"+suffix
		testDir = "/test/specs/" + suffix
		ticketIDs = nil
		paseoProjectID, projectKey = "", ""
		isolated = false
		for _, label := range CurrentSpecReport().Labels() {
			if label == "restart" {
				isolated = true
			}
		}
		container = nil
		awfContainer = nil
		if isolated {
			nw, networkErr := network.New(ctx)
			Expect(networkErr).NotTo(HaveOccurred())
			DeferCleanup(func() { Expect(nw.Remove(context.Background())).To(Succeed()) })
			awfContainer, err = testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
				ContainerRequest: testcontainers.ContainerRequest{
					Image: suite.Image, Entrypoint: []string{"/usr/bin/tini", "-g", "--", "/usr/local/bin/awf"}, Cmd: []string{"serve"},
					Env:      map[string]string{"AWF_SIGNING_KEY": os.Getenv("AWF_INTEGRATION_SIGNING_KEY"), "AWF_SERVER_ADDR": "0.0.0.0:8080", "AWF_SERVER_DB_PATH": "/tmp/awf.db", "AWF_SERVER_PASEO_HOST": "paseo:6767", "AWF_SERVER_ADVERTISED_URL": "http://awf:8080"},
					Networks: []string{nw.Name}, NetworkAliases: map[string][]string{nw.Name: {"awf"}},
					WaitingFor: wait.ForExec([]string{"node", "-e", `fetch("http://127.0.0.1:8080/api/v1/board").then(r=>{if(r.status!==401)process.exit(1)}).catch(()=>process.exit(1))`}).WithStartupTimeout(60 * time.Second),
				}, Started: true,
			})
			Expect(err).NotTo(HaveOccurred())
			DeferCleanup(func() { Expect(awfContainer.Terminate(context.Background())).To(Succeed()) })
			container, err = testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
				ContainerRequest: testcontainers.ContainerRequest{Image: suite.Image, Env: map[string]string{"AWF_SERVER": "http://awf:8080", "AWF_TOKEN": os.Getenv("AWF_INTEGRATION_TOKEN"), "PASEO_HOSTNAMES": "paseo"}, Networks: []string{nw.Name}, NetworkAliases: map[string][]string{nw.Name: {"paseo"}}, WaitingFor: wait.ForExec([]string{"test", "-f", "/test/ready.json"}).WithStartupTimeout(120 * time.Second)}, Started: true,
			})
		} else {
			container, err = testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
				ContainerRequest: testcontainers.ContainerRequest{Name: suite.Container, Image: suite.Image}, Reuse: true,
			})
			if err == nil {
				awfContainer, err = testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
					ContainerRequest: testcontainers.ContainerRequest{Name: suite.AWFContainer, Image: suite.AWFImage}, Reuse: true,
				})
				if err == nil && awfContainer.GetContainerID() != suite.AWFContainerID {
					err = fmt.Errorf("shared AWF container changed: expected %s, got %s", suite.AWFContainerID, awfContainer.GetContainerID())
				}
			}
		}
		if !isolated && container != nil && container.GetContainerID() != suite.ContainerID {
			// Never run per-spec cleanup against an unexpected container.
			err = fmt.Errorf("shared runtime changed: expected %s, got %s", suite.ContainerID, container.GetContainerID())
			container = nil
		}
		if container != nil {
			DeferCleanup(func() {
				if CurrentSpecReport().Failed() {
					logs, logErr := container.Logs(context.Background())
					if logErr == nil {
						_, _ = io.Copy(GinkgoWriter, logs)
						_ = logs.Close()
					}
				}
				if isolated {
					Expect(container.Terminate(context.Background())).To(Succeed())
					return
				}
				var cleanupErrors []string
				// Recover the project by its unique path if setup failed after
				// registration but before returning or parsing the project ID.
				if err := deleteOwnedProject(context.Background(), container, testDir+"/project", paseoProjectID); err != nil {
					cleanupErrors = append(cleanupErrors, fmt.Sprintf("Paseo project: %v", err))
				}
				for _, id := range ticketIDs {
					code, output, err := execInContainer(context.Background(), container, "awf", "ticket", "delete", id)
					if err != nil || (code != 0 && !strings.Contains(output, "404")) {
						cleanupErrors = append(cleanupErrors, fmt.Sprintf("ticket %s: %v %s", id, err, output))
					}
				}
				for _, repo := range []string{testDir + "/project", testDir + "/other/project"} {
					if err := removeOwnedWorktrees(context.Background(), container, repo); err != nil {
						cleanupErrors = append(cleanupErrors, fmt.Sprintf("worktree cleanup: %v", err))
					}
				}
				code, output, err := execInContainer(context.Background(), container, "rm", "-rf", testDir)
				if err != nil || code != 0 {
					cleanupErrors = append(cleanupErrors, fmt.Sprintf("temporary files: %v %s", err, output))
				}
				Expect(cleanupErrors).To(BeEmpty(), "test-owned resource cleanup failed")
			})
		}
		Expect(err).NotTo(HaveOccurred())
		if !isolated {
			Expect(container.GetContainerID()).To(Equal(suite.ContainerID), "must attach to the Compose-owned runtime")
		}
		script := `set -eu; mkdir -p "$1/project"; git init -q -b main "$1/project"; printf 'integration fixture\n' > "$1/project/README.md"; git -C "$1/project" add README.md; git -C "$1/project" -c user.name=AWF-Test -c user.email=awf-test@example.invalid commit -qm fixture`
		code, output, err := execInContainer(ctx, container, "sh", "-c", script, "sh", testDir)
		Expect(err).NotTo(HaveOccurred())
		Expect(code).To(Equal(0), output)
		code, output, err = execInContainer(ctx, container, "paseo", "project", "create", testDir+"/project", "--json")
		Expect(err).NotTo(HaveOccurred())
		Expect(code).To(Equal(0), output)
		var registered struct {
			ProjectID string `json:"projectId"`
		}
		Expect(json.Unmarshal([]byte(output), &registered)).To(Succeed())
		paseoProjectID = registered.ProjectID
		Expect(paseoProjectID).NotTo(BeEmpty())
		script = `const fs=require("fs");const r=JSON.parse(fs.readFileSync(process.env.PASEO_HOME+"/projects/projects.json"));const p=r.find(x=>x.projectId===process.argv[1]);if(!p?.projectKey)process.exit(1);console.log(p.projectKey)`
		code, output, err = execInContainer(ctx, container, "node", "-e", script, paseoProjectID)
		Expect(err).NotTo(HaveOccurred())
		Expect(code).To(Equal(0), output)
		projectKey = strings.TrimSpace(output)
	})
	sandboxPath := func(path string) string {
		if strings.HasPrefix(path, "/tmp/") {
			return testDir + "/" + strings.TrimPrefix(path, "/tmp/")
		}
		if path == "/test/runtime.yaml" {
			return testDir + "/runtime.yaml"
		}
		return path
	}
	copyData := func(data []byte, path string, mode int64) error {
		if strings.HasSuffix(path, ".yaml") {
			data = []byte(strings.ReplaceAll(strings.ReplaceAll(string(data), "project: integration\n", "project: "+projectName+"\n"), "project: runtime\n", "project: "+runtimeName+"\n"))
		}
		return container.CopyToContainer(ctx, data, sandboxPath(path), mode)
	}
	copyFile := func(hostPath, path string, mode int64) error {
		data, err := os.ReadFile(hostPath)
		if err != nil {
			return err
		}
		return copyData(data, path, mode)
	}
	run := func(args ...string) (int, string) {
		for i, arg := range args {
			switch arg {
			case "integration":
				args[i] = projectName
			case "runtime":
				args[i] = runtimeName
			default:
				args[i] = sandboxPath(arg)
			}
		}
		code, reader, err := container.Exec(ctx, append([]string{"awf"}, args...), tc_exec.Multiplexed())
		Expect(err).NotTo(HaveOccurred())
		output, err := io.ReadAll(reader)
		Expect(err).NotTo(HaveOccurred())
		if code == 0 && len(args) >= 2 && args[0] == "ticket" && args[1] == "create" {
			var t api.Ticket
			if json.Unmarshal(output, &t) == nil && t.Id > 0 {
				ticketIDs = append(ticketIDs, strconv.FormatInt(t.Id, 10))
			}
		}
		return code, string(output)
	}
	command := func(args ...string) string {
		code, output := run(args...)
		Expect(code).To(Equal(0), output)
		return output
	}
	runtimeCommand := func(args ...string) string {
		code, reader, err := container.Exec(ctx, args, tc_exec.Multiplexed())
		Expect(err).NotTo(HaveOccurred())
		output, err := io.ReadAll(reader)
		Expect(err).NotTo(HaveOccurred())
		Expect(code).To(Equal(0), string(output))
		return string(output)
	}
	getTicket := func(id string) api.Ticket {
		var ticket api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "show", id, "-o", "json")), &ticket)).To(Succeed())
		return ticket
	}
	dispatchRuntime := func() string {
		Expect(projectKey).NotTo(BeEmpty())
		fixture, err := os.ReadFile("testdata/runtime.yaml")
		Expect(err).NotTo(HaveOccurred())
		Expect(copyData([]byte(strings.ReplaceAll(string(fixture), "PROJECT_KEY", projectKey)), "/test/runtime.yaml", 0644)).To(Succeed())
		command("apply", "-f", "/test/runtime.yaml")
		var ticket api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "create", "--project", "runtime", "--workflow", "feature", "--title", "Runtime integration", "-o", "json")), &ticket)).To(Succeed())
		id := strconv.FormatInt(ticket.Id, 10)
		command("ticket", "dispatch", id, "-o", "json")
		return id
	}
	It("enforces authentication and admin token scopes through the CLI", func() {
		id := createStandalone(command)
		code, output, err := execInContainer(ctx, container, "env", "AWF_TOKEN=", "awf", "ticket", "show", id)
		Expect(err).NotTo(HaveOccurred())
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("401"))
		code, output, err = execInContainer(ctx, container, "env", "AWF_TOKEN=not-a-token", "awf", "ticket", "show", id)
		Expect(err).NotTo(HaveOccurred())
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("401"))
		code, output, err = execInContainer(ctx, container, "env", "AWF_SIGNING_KEY="+os.Getenv("AWF_INTEGRATION_SIGNING_KEY"), "awf", "token", "issue", "--name", "readonly", "--scope", "tickets:read")
		Expect(err).NotTo(HaveOccurred())
		Expect(code).To(Equal(0), output)
		credential := "AWF_TOKEN=" + strings.TrimSpace(output)
		code, output, err = execInContainer(ctx, container, "env", credential, "awf", "ticket", "show", id)
		Expect(err).NotTo(HaveOccurred())
		Expect(code).To(Equal(0), output)
		code, output, err = execInContainer(ctx, container, "env", credential, "awf", "ticket", "delete", id)
		Expect(err).NotTo(HaveOccurred())
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("403"))
	})
	It("enforces ticket agent access across handoffs", func() {
		fixture, err := os.ReadFile("testdata/runtime.yaml")
		Expect(err).NotTo(HaveOccurred())
		Expect(copyData([]byte(strings.ReplaceAll(string(fixture), "PROJECT_KEY", projectKey)), "/test/runtime.yaml", 0644)).To(Succeed())
		command("apply", "-f", "/test/runtime.yaml")
		var ticket api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "create", "--project", "runtime", "--workflow", "feature", "--title", "Agent auth", "-o", "json")), &ticket)).To(Succeed())
		id := strconv.FormatInt(ticket.Id, 10)
		otherID := createStandalone(command)
		var receipt api.LaunchDispatchReceipt
		Expect(json.Unmarshal([]byte(command("ticket", "dispatch", id, "-o", "json")), &receipt)).To(Succeed())
		issueAgentToken := func(name, binding string) string {
			now := time.Now()
			token, err := auth.Sign([]byte(os.Getenv("AWF_INTEGRATION_SIGNING_KEY")), auth.Claims{Issuer: auth.Issuer, Audience: auth.Audience, Subject: auth.Subject("project", runtimeName, "ticket", id, "agent", name), Role: "project_agent", Scope: "ticket:read ticket:transition", SessionID: binding, IssuedAt: now.Unix(), ExpiresAt: now.Add(time.Hour).Unix(), ID: "integration-agent-test"})
			Expect(err).NotTo(HaveOccurred())
			return "AWF_TOKEN=" + token
		}
		developer := issueAgentToken("developer", receipt.DispatchId)
		code, output, err := execInContainer(ctx, container, "env", developer, "awf", "ticket", "show", id)
		Expect(err).NotTo(HaveOccurred())
		Expect(code).To(Equal(0), output)
		code, output, err = execInContainer(ctx, container, "env", developer, "awf", "ticket", "show", otherID)
		Expect(err).NotTo(HaveOccurred())
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("403"))
		command("ticket", "transition", id)
		command("ticket", "transition", id)
		command("ticket", "transition", id)
		var assigned api.Ticket
		Eventually(func() bool {
			assigned = getTicket(id)
			return assigned.Handoff != nil && assigned.Handoff.Status == "sent"
		}, 60*time.Second, 200*time.Millisecond).Should(BeTrue())
		code, output, err = execInContainer(ctx, container, "env", developer, "awf", "ticket", "show", id)
		Expect(err).NotTo(HaveOccurred())
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("403"))
		tester := issueAgentToken("tester", assigned.Handoff.Id)
		code, output, err = execInContainer(ctx, container, "env", tester, "awf", "ticket", "show", id)
		Expect(err).NotTo(HaveOccurred())
		Expect(code).To(Equal(0), output)
	})
	It("isolates concurrent projects, tickets and Paseo workspaces", func() {
		otherPath := testDir + "/other/project"
		otherID := ""
		DeferCleanup(func() {
			Expect(deleteOwnedProject(context.Background(), container, otherPath, otherID)).To(Succeed())
		})
		script := `set -eu; mkdir -p "$1"; git init -q -b main "$1"; printf 'second fixture\n' > "$1/README.md"; git -C "$1" add README.md; git -C "$1" -c user.name=AWF-Test -c user.email=awf-test@example.invalid commit -qm fixture`
		code, output, err := execInContainer(ctx, container, "sh", "-c", script, "sh", otherPath)
		Expect(err).NotTo(HaveOccurred())
		Expect(code).To(Equal(0), output)
		code, output, err = execInContainer(ctx, container, "paseo", "project", "create", otherPath, "--json")
		Expect(err).NotTo(HaveOccurred())
		Expect(code).To(Equal(0), output)
		var registered struct {
			ProjectID string `json:"projectId"`
		}
		Expect(json.Unmarshal([]byte(output), &registered)).To(Succeed())
		otherID = registered.ProjectID
		Expect(otherID).NotTo(BeEmpty())
		Expect(otherID).NotTo(Equal(paseoProjectID))
		script = `const fs=require("fs");const r=JSON.parse(fs.readFileSync(process.env.PASEO_HOME+"/projects/projects.json"));const p=r.find(x=>x.projectId===process.argv[1]);if(!p?.projectKey)process.exit(1);console.log(p.projectKey)`
		code, output, err = execInContainer(ctx, container, "node", "-e", script, otherID)
		Expect(err).NotTo(HaveOccurred())
		Expect(code).To(Equal(0), output)
		otherKey := strings.TrimSpace(output)
		Expect(otherKey).NotTo(Equal(projectKey))
		fixture, err := os.ReadFile("testdata/runtime.yaml")
		Expect(err).NotTo(HaveOccurred())
		otherName := runtimeName + "-other"
		for _, project := range []struct{ name, key, filename string }{{runtimeName, projectKey, "first.yaml"}, {otherName, otherKey, "second.yaml"}} {
			data := strings.ReplaceAll(string(fixture), "project: runtime", "project: "+project.name)
			data = strings.ReplaceAll(data, "PROJECT_KEY", project.key)
			Expect(copyData([]byte(data), "/tmp/"+project.filename, 0644)).To(Succeed())
			command("apply", "-f", "/tmp/"+project.filename)
		}
		type result struct {
			index, code int
			output      string
			err         error
		}
		createResults := make(chan result, 2)
		for i, name := range []string{runtimeName, otherName} {
			go func(i int, name string) {
				code, output, err := execInContainer(ctx, container, "awf", "ticket", "create", "--project", name, "--workflow", "feature", "--title", "Concurrent project", "-o", "json")
				createResults <- result{i, code, output, err}
			}(i, name)
		}
		tickets := make([]api.Ticket, 2)
		var creates []result
		for range 2 {
			creates = append(creates, <-createResults)
		}
		for _, r := range creates {
			if r.err == nil && r.code == 0 && json.Unmarshal([]byte(r.output), &tickets[r.index]) == nil && tickets[r.index].Id > 0 {
				ticketIDs = append(ticketIDs, strconv.FormatInt(tickets[r.index].Id, 10))
			}
		}
		for _, r := range creates {
			Expect(r.err).NotTo(HaveOccurred())
			Expect(r.code).To(Equal(0), r.output)
			Expect(tickets[r.index].Id).To(BeNumerically(">", 0))
		}
		Expect(tickets[0].Id).NotTo(Equal(tickets[1].Id))
		dispatchResults := make(chan result, 2)
		for i, ticket := range tickets {
			go func(i int, id int64) {
				code, output, err := execInContainer(ctx, container, "awf", "ticket", "dispatch", strconv.FormatInt(id, 10), "-o", "json")
				dispatchResults <- result{i, code, output, err}
			}(i, ticket.Id)
		}
		receipts := make([]api.LaunchDispatchReceipt, 2)
		var dispatches []result
		for range 2 {
			dispatches = append(dispatches, <-dispatchResults)
		}
		for _, r := range dispatches {
			Expect(r.err).NotTo(HaveOccurred())
			Expect(r.code).To(Equal(0), r.output)
			Expect(json.Unmarshal([]byte(r.output), &receipts[r.index])).To(Succeed())
		}
		Expect(receipts[0].Workspace.WorkspaceId).NotTo(Equal(receipts[1].Workspace.WorkspaceId))
		Expect(receipts[0].Workspace.Directory).NotTo(Equal(receipts[1].Workspace.Directory))
		Expect(receipts[0].AgentId).NotTo(Equal(receipts[1].AgentId))
		for i, name := range []string{runtimeName, otherName} {
			ticket := getTicket(strconv.FormatInt(tickets[i].Id, 10))
			Expect(ticket.Agent).NotTo(BeNil())
			Expect(ticket.Project).To(HaveValue(Equal(name)))
			Expect(ticket.Agent.AgentId).To(Equal(receipts[i].AgentId))
			Expect(ticket.Agent.WorkspaceId).To(HaveValue(Equal(receipts[i].Workspace.WorkspaceId)))
		}
		// Simulate setup losing its project-create response: cleanup must find
		// and remove only the project at this spec's unique path.
		Expect(deleteOwnedProject(ctx, container, otherPath, "")).To(Succeed())
		Expect(removeOwnedWorktrees(ctx, container, otherPath)).To(Succeed())
		code, _, err = execInContainer(ctx, container, "test", "-e", receipts[1].Workspace.Directory)
		Expect(err).NotTo(HaveOccurred())
		Expect(code).NotTo(Equal(0), "second project's worktree should be removed")
		code, _, err = execInContainer(ctx, container, "test", "-d", receipts[0].Workspace.Directory)
		Expect(err).NotTo(HaveOccurred())
		Expect(code).To(Equal(0), "first project's worktree must remain")
		remaining, err := projectIDForPath(ctx, container, otherPath)
		Expect(err).NotTo(HaveOccurred())
		Expect(remaining).To(BeEmpty())
		otherID = ""
	})
	It("runs command checks on the Paseo workspace and blocks failures", func() {
		fixture, err := os.ReadFile("testdata/runtime.yaml")
		Expect(err).NotTo(HaveOccurred())
		workflow := strings.ReplaceAll(string(fixture), "PROJECT_KEY", projectKey)
		workflow = strings.Replace(workflow, "          prompt: Implement the change.\n", "          prompt: Implement the change.\n          verification:\n            execution: worker-workspace\n            checks:\n              - name: tests\n                kind: command\n                command: {run: 'test -f check-pass', timeout: 20s}\n", 1)
		Expect(copyData([]byte(workflow), "/test/runtime.yaml", 0644)).To(Succeed())
		command("apply", "-f", "/test/runtime.yaml")
		var ticket api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "create", "--project", "runtime", "--workflow", "feature", "--title", "Remote checks", "-o", "json")), &ticket)).To(Succeed())
		id := strconv.FormatInt(ticket.Id, 10)
		command("ticket", "dispatch", id, "-o", "json")
		command("ticket", "transition", id)
		command("ticket", "transition", id)
		code, output := run("ticket", "transition", id, "-o", "json")
		Expect(code).NotTo(Equal(0))
		var failure api.VerificationError
		Expect(json.NewDecoder(strings.NewReader(output)).Decode(&failure)).To(Succeed())
		Expect(failure.Verification.Status).To(Equal("failed"))
		Expect(*failure.Verification.Checks).To(HaveLen(1))
		Expect((*failure.Verification.Checks)[0].ExitCode).To(HaveValue(Equal(int64(1))))
		Expect(getTicket(id).Stage).To(HaveValue(Equal("implement")))
		timedWorkflow := strings.Replace(workflow, "run: 'test -f check-pass', timeout: 20s", "run: 'sleep 30', timeout: 1s", 1)
		Expect(copyData([]byte(timedWorkflow), "/test/runtime.yaml", 0644)).To(Succeed())
		command("apply", "-f", "/test/runtime.yaml")
		code, output = run("ticket", "transition", id, "-o", "json")
		Expect(code).NotTo(Equal(0))
		Expect(json.NewDecoder(strings.NewReader(output)).Decode(&failure)).To(Succeed())
		Expect((*failure.Verification.Checks)[0].Status).To(Equal("timed_out"))
		Expect(getTicket(id).Stage).To(HaveValue(Equal("implement")))
		Expect(copyData([]byte(workflow), "/test/runtime.yaml", 0644)).To(Succeed())
		command("apply", "-f", "/test/runtime.yaml")
		workspace := getTicket(id).Agent.WorkspaceId
		Expect(workspace).NotTo(BeNil())
		var workspaces []struct {
			ID  string `json:"workspaceId"`
			Cwd string `json:"cwd"`
		}
		Expect(json.Unmarshal([]byte(runtimeCommand("paseo", "workspace", "ls", "--json")), &workspaces)).To(Succeed())
		var cwd string
		for _, w := range workspaces {
			if w.ID == *workspace {
				cwd = w.Cwd
			}
		}
		Expect(cwd).NotTo(BeEmpty())
		runtimeCommand("touch", cwd+"/check-pass")
		command("ticket", "transition", id)
		Expect(getTicket(id).Stage).To(HaveValue(Equal("testing")))
		// Every attempt stays readable after the ticket moves on: failed, timed out, then passed.
		script := `const r = await fetch(process.env.AWF_SERVER + "/api/v1/tickets/" + process.argv[1] + "/verifications", {headers:{authorization:"Bearer "+process.env.AWF_TOKEN}}); const body = await r.text(); if (!r.ok) { console.error(body); process.exit(1); } console.log(body);`
		var history api.VerificationList
		Expect(json.Unmarshal([]byte(runtimeCommand("node", "--input-type=module", "-e", script, id)), &history)).To(Succeed())
		Expect(history).To(HaveLen(3))
		Expect((*history[0].Checks)[0].Status).To(Equal("failed"))
		Expect((*history[1].Checks)[0].Status).To(Equal("timed_out"))
		Expect((*history[2].Checks)[0].Status).To(Equal("passed"))
		for _, attempt := range history {
			Expect(attempt.From).To(Equal("implement"))
			Expect(attempt.To).To(Equal("testing"))
		}
		Eventually(func() bool { t := getTicket(id); return t.Handoff != nil && t.Handoff.Status == "sent" }, 60*time.Second, 200*time.Millisecond).Should(BeTrue())
	})
	It("launches a Paseo agent through the server API", func() {
		fixture, err := os.ReadFile("testdata/runtime.yaml")
		Expect(err).NotTo(HaveOccurred())
		Expect(copyData([]byte(strings.ReplaceAll(string(fixture), "PROJECT_KEY", projectKey)), "/test/runtime.yaml", 0644)).To(Succeed())
		command("apply", "-f", "/test/runtime.yaml")
		var ticket api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "create", "--project", "runtime", "--workflow", "feature", "--title", "API dispatch", "-o", "json")), &ticket)).To(Succeed())
		script := `const r = await fetch(process.env.AWF_SERVER + "/api/v1/tickets/" + process.argv[1] + "/dispatch", {method:"POST",headers:{"content-type":"application/json","authorization":"Bearer "+process.env.AWF_TOKEN},body:JSON.stringify({server_url:process.env.AWF_SERVER,base:"main"})}); const body = await r.text(); if (!r.ok) { console.error(body); process.exit(1); } console.log(body);`
		var receipt api.LaunchDispatchReceipt
		Expect(json.Unmarshal([]byte(runtimeCommand("node", "--input-type=module", "-e", script, strconv.FormatInt(ticket.Id, 10))), &receipt)).To(Succeed())
		Expect(receipt.TicketId).To(Equal(ticket.Id))
		Expect(receipt.AgentId).NotTo(BeEmpty())
		Expect(getTicket(strconv.FormatInt(ticket.Id, 10)).Agent.AgentId).To(Equal(receipt.AgentId))
	})
	It("dispatches and hands off through Paseo without access to its filesystem", func() {
		code, output, err := execInContainer(ctx, awfContainer, "test", "!", "-e", testDir+"/project")
		Expect(err).NotTo(HaveOccurred())
		Expect(code).To(Equal(0), output)
		code, output, err = execInContainer(ctx, awfContainer, "test", "!", "-e", "/test/paseo/projects/projects.json")
		Expect(err).NotTo(HaveOccurred())
		Expect(code).To(Equal(0), output)
		id := dispatchRuntime()
		fixture, err := os.ReadFile("testdata/runtime.yaml")
		Expect(err).NotTo(HaveOccurred())
		data := strings.ReplaceAll(string(fixture), "PROJECT_KEY", projectKey)
		data = strings.Replace(data, "          verification:\n            gates:\n              - name: acceptance", "        - name: rework\n          agent: developer\n        - name: retesting\n          agent: tester\n          verification:\n            gates:\n              - name: acceptance", 1)
		Expect(copyData([]byte(data), "/test/ordered-handoff.yaml", 0644)).To(Succeed())
		command("apply", "-f", "/test/ordered-handoff.yaml")
		initial := getTicket(id)
		Expect(initial.Agent).NotTo(BeNil())
		developer := initial.Agent.AgentId
		command("ticket", "transition", id)
		command("ticket", "transition", id)
		command("ticket", "transition", id)
		var tester string
		Eventually(func() bool {
			current := getTicket(id)
			if current.Handoff != nil && current.Handoff.Status == "sent" && current.Agent != nil && current.Agent.AgentId != developer {
				tester = current.Agent.AgentId
				return true
			}
			return false
		}, 60*time.Second, 200*time.Millisecond).Should(BeTrue())
		command("ticket", "transition", id)
		Eventually(func() bool {
			current := getTicket(id)
			return current.Handoff != nil && current.Handoff.Status == "sent" && current.Agent != nil && current.Agent.AgentId == developer
		}, 60*time.Second, 200*time.Millisecond).Should(BeTrue())
		command("ticket", "transition", id)
		Eventually(func() bool {
			current := getTicket(id)
			return current.Handoff != nil && current.Handoff.Status == "sent" && current.Agent != nil && current.Agent.AgentId == tester
		}, 60*time.Second, 200*time.Millisecond).Should(BeTrue())
	})
	It("reports when the current Paseo agent stops, then archives and deletes the unfinished ticket", func() {
		id := dispatchRuntime()
		command("ticket", "transition", id)
		// The mock agent finishes its turn without moving the ticket.
		var waiting api.Ticket
		Eventually(func() api.TicketStatus {
			waiting = getTicket(id)
			return waiting.Status
		}, 60*time.Second, 500*time.Millisecond).Should(Equal(api.TicketStatusAwaitingInput))
		Expect(waiting.Agent).NotTo(BeNil())
		Expect(waiting.AgentState).NotTo(BeNil())
		Expect(waiting.AgentState.AgentId).To(Equal(waiting.Agent.AgentId))
		Expect(waiting.AgentState.State).To(Equal(api.AgentStateStateIdle))
		Expect(waiting.StatusReason).To(HaveValue(ContainSubstring("waiting for input")))
		Expect(command("ticket", "show", id)).To(ContainSubstring("Status: awaiting_input."))
		runtimeCommand("paseo", "archive", waiting.Agent.AgentId, "--force", "--json")
		var stopped api.Ticket
		Eventually(func() api.TicketStatus {
			stopped = getTicket(id)
			return stopped.Status
		}, 30*time.Second, 500*time.Millisecond).Should(Equal(api.TicketStatusFailed))
		Expect(stopped.AgentState.State).To(Equal(api.AgentStateStateMissing))
		// The user gives up on the unfinished ticket: archive it, then delete it.
		var archived api.ArchiveResult
		Expect(json.Unmarshal([]byte(command("ticket", "archive", id, "-o", "json")), &archived)).To(Succeed())
		Expect(archived.Ticket.Status).To(Equal(api.TicketStatusArchived))
		Expect(archived.Ticket.Stage).To(HaveValue(Equal("design")))
		Expect(archived.WorkspaceArchive.Status).To(Equal("archived"))
		command("ticket", "delete", id)
		code, _ := run("ticket", "show", id)
		Expect(code).NotTo(Equal(0))
	})
	It("dispatches real Paseo sessions, resumes named agents and delivers approval wakeups", func() {
		id := dispatchRuntime()
		fixture, err := os.ReadFile("testdata/runtime.yaml")
		Expect(err).NotTo(HaveOccurred())
		data := strings.ReplaceAll(string(fixture), "PROJECT_KEY", projectKey)
		data = strings.Replace(data, "          verification:\n            gates:\n              - name: acceptance", "        - name: rework\n          agent: developer\n        - name: retesting\n          agent: tester\n          verification:\n            gates:\n              - name: acceptance", 1)
		Expect(copyData([]byte(data), "/test/ordered-handoff.yaml", 0644)).To(Succeed())
		command("apply", "-f", "/test/ordered-handoff.yaml")
		initial := getTicket(id)
		Expect(initial.Agent).NotTo(BeNil())
		Expect(initial.Agent.Name).To(HaveValue(Equal("developer")))
		Expect(initial.Agent.WorkspaceId).NotTo(BeNil())
		developer, workspace := initial.Agent.AgentId, *initial.Agent.WorkspaceId
		var source struct {
			Cwd           string
			Provider      string
			ParentAgentId *string
		}
		Expect(json.Unmarshal([]byte(runtimeCommand("paseo", "inspect", developer, "--json")), &source)).To(Succeed())
		Expect(source.Provider).To(Equal("mock"))
		Expect(source.ParentAgentId).To(BeNil())
		Expect(source.Cwd).To(HavePrefix("/test/worktrees/"))
		Expect(source.Cwd).NotTo(Equal("/test/project"))
		code, _ := run("ticket", "dispatch", id)
		Expect(code).NotTo(Equal(0))
		command("ticket", "transition", id)
		command("ticket", "transition", id)
		Expect(getTicket(id).Agent.AgentId).To(Equal(developer))
		var output string
		var yielded api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "transition", id, "-o", "json")), &yielded)).To(Succeed())
		Expect(yielded.NextAction).To(HaveValue(Equal(api.TicketNextAction("yield"))))
		Expect(yielded.Prompt).To(BeNil())
		var assigned api.Ticket
		Eventually(func() bool {
			assigned = getTicket(id)
			return assigned.Handoff != nil && assigned.Handoff.Status == "sent"
		}, 60*time.Second, 200*time.Millisecond).Should(BeTrue())
		Expect(assigned.Agent.Name).To(HaveValue(Equal("tester")))
		tester := assigned.Agent.AgentId
		Expect(tester).NotTo(Equal(developer))
		Expect(assigned.Agent.WorkspaceId).To(HaveValue(Equal(workspace)))
		Expect(assigned.Agents).To(HaveValue(HaveLen(2)))
		Expect(assigned.Prompt).To(HaveValue(ContainSubstring("DESTINATION-TESTER-PROMPT")))
		var destination struct {
			Cwd           string
			Provider      string
			ParentAgentId *string
		}
		Expect(json.Unmarshal([]byte(runtimeCommand("paseo", "inspect", tester, "--json")), &destination)).To(Succeed())
		Expect(destination.Cwd).To(Equal(source.Cwd))
		Expect(destination.Provider).To(Equal("mock"))
		Expect(destination.ParentAgentId).To(BeNil())
		command("ticket", "transition", id)
		Eventually(func() bool {
			ticket := getTicket(id)
			return ticket.Handoff != nil && ticket.Handoff.Status == "sent" && ticket.Agent.AgentId == developer
		}, 60*time.Second, 200*time.Millisecond).Should(BeTrue())
		command("ticket", "transition", id)
		Eventually(func() bool {
			ticket := getTicket(id)
			return ticket.Handoff != nil && ticket.Handoff.Status == "sent" && ticket.Agent.AgentId == tester
		}, 60*time.Second, 200*time.Millisecond).Should(BeTrue())
		var sessions []struct {
			ID string `json:"id"`
		}
		Expect(json.Unmarshal([]byte(runtimeCommand("paseo", "ls", "--global", "--label", "awf-ticket="+id, "--json")), &sessions)).To(Succeed())
		Expect(sessions).To(HaveLen(2))
		code, output = run("ticket", "transition", id, "-o", "json")
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("waiting_for_human"))
		gated := getTicket(id)
		Expect(gated.HumanGates).To(HaveValue(HaveLen(1)))
		gate := (*gated.HumanGates)[0]
		command("ticket", "accept", id, "--approval", gate.Id)
		Eventually(func() string {
			ticket := getTicket(id)
			if ticket.HumanGates == nil || len(*ticket.HumanGates) != 1 || (*ticket.HumanGates)[0].Wakeup == nil {
				return ""
			}
			return (*ticket.HumanGates)[0].Wakeup.Status
		}, 45*time.Second, 200*time.Millisecond).Should(Equal("sent"))
		Eventually(func() string {
			return runtimeCommand("paseo", "logs", tester, "--tail", "100", "--json")
		}, 30*time.Second, 500*time.Millisecond).Should(ContainSubstring("AWF human approval " + gate.Id + " was accepted"))
		command("ticket", "transition", id)
		var archived api.ArchiveResult
		Expect(json.Unmarshal([]byte(command("ticket", "archive", id, "-o", "json")), &archived)).To(Succeed())
		Expect(archived.WorkspaceArchive.Status).To(Equal("archived"))
		var workspaces []struct {
			WorkspaceID string `json:"workspaceId"`
		}
		Expect(json.Unmarshal([]byte(runtimeCommand("paseo", "workspace", "ls", "--background", "--json")), &workspaces)).To(Succeed())
		for _, active := range workspaces {
			Expect(active.WorkspaceID).NotTo(Equal(workspace))
		}
	})
	It("retains its real Paseo assignment and workspace across a dependency container restart", Label("restart"), func() {
		id := dispatchRuntime()
		command("ticket", "transition", id)
		before := getTicket(id)
		Expect(container.Stop(ctx, nil)).To(Succeed())
		Expect(container.Start(ctx)).To(Succeed())
		after := getTicket(id)
		Expect(after.Agent.AgentId).To(Equal(before.Agent.AgentId))
		Expect(after.Agent.WorkspaceId).To(Equal(before.Agent.WorkspaceId))
		Expect(after.Stage).To(HaveValue(Equal("design")))
		Expect(runtimeCommand("paseo", "inspect", after.Agent.AgentId, "--json")).To(ContainSubstring(after.Agent.AgentId))
		command("ticket", "transition", id)
		Expect(getTicket(id).Agent.AgentId).To(Equal(before.Agent.AgentId))
	})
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
		Expect(copyFile(fixture, "/tmp/workflow.yaml", 0644)).To(Succeed())
		var applied api.ApplyResult
		Expect(json.Unmarshal([]byte(command("apply", "-f", "/tmp/workflow.yaml", "-o", "json")), &applied)).To(Succeed())
		Expect(applied.Project).To(Equal(projectName))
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
		Expect(project.Spec.Workflows["feature"].Stages[0].Name).To(Equal("design"))
		Expect(json.Unmarshal([]byte(command("ticket", "transition", "-o", "json", id)), &ticket)).To(Succeed())
		Expect(ticket.Stage).To(HaveValue(Equal("design")))
		Expect(json.Unmarshal([]byte(command("ticket", "transition", "-o", "json", id)), &ticket)).To(Succeed())
		Expect(ticket.Stage).To(HaveValue(Equal("done")))
	})
	apply := func(name string) {
		fixture, err := filepath.Abs("testdata/" + name + ".yaml")
		Expect(err).NotTo(HaveOccurred())
		Expect(copyFile(fixture, "/tmp/"+name+".yaml", 0644)).To(Succeed())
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
		Expect(copyData([]byte(withRuntime), "/tmp/key.yaml", 0644)).To(Succeed())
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
		Expect(developer.Provider.Name).To(HaveValue(Equal("isodev-codex")))
		Expect(developer.Provider.Codex.Model).To(HaveValue(Equal("gpt-6.1")))
		stages := project.Spec.Workflows["feature"].Stages
		Expect(stages).To(HaveLen(1))
		Expect(stages[0].Name).To(Equal("design"))
		Expect(stages[0].Agent).To(HaveValue(Equal("developer")))
		id := create()
		command("ticket", "transition", id)
		instructions := command("ticket", "instructions", id)
		Expect(instructions).To(ContainSubstring("Follow project conventions."))
		Expect(instructions).To(ContainSubstring("Design the change."))
		code, output := run("ticket", "transition", "-o", "json", id)
		Expect(code).NotTo(Equal(0))
		var failure api.VerificationError
		Expect(json.NewDecoder(strings.NewReader(output)).Decode(&failure)).To(Succeed())
		Expect(failure.Verification.Status).To(Equal("waiting_for_human"))
		Expect(failure.Verification.Checks == nil || len(*failure.Verification.Checks) == 0).To(BeTrue())
		Expect(failure.Verification.Gates).NotTo(BeNil())
		Expect((*failure.Verification.Gates)[0].Name).To(Equal("acceptance"))
		command("ticket", "accept", id)
		command("ticket", "transition", id)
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
			Expect(copyData([]byte(invalid), "/tmp/invalid.yaml", 0644)).To(Succeed())
			code, _ := run("apply", "-f", "/tmp/invalid.yaml")
			Expect(code).NotTo(Equal(0))
		}
		Expect(command("project", "show", "integration")).To(ContainSubstring("gpt-6.1"))
	})

	It("atomically queues a named-agent switch and returns yield without destination work", Label("restart"), func() {
		fixture, err := os.ReadFile("testdata/agents.yaml")
		Expect(err).NotTo(HaveOccurred())
		data := strings.Replace(string(fixture), "              - name: acceptance", "              - name: acceptance\n        - name: verify\n          agent: reviewer\n          prompt: DESTINATION-ONLY-INSTRUCTIONS", 1)
		Expect(copyData([]byte(data), "/tmp/two-agents.yaml", 0644)).To(Succeed())
		command("apply", "-f", "/tmp/two-agents.yaml")
		id := create()
		command("ticket", "claim", id, "--host-id", "host", "--workspace-id", "workspace", "--agent-id", "developer-session")
		command("ticket", "transition", id)
		// The gate still prevents both the stage change and runtime activation.
		code, _ := run("ticket", "transition", id)
		Expect(code).NotTo(Equal(0))
		command("ticket", "accept", id)
		var moved api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "transition", id, "-o", "json")), &moved)).To(Succeed())
		Expect(moved.NextAction).NotTo(BeNil())
		Expect(string(*moved.NextAction)).To(Equal("yield"))
		Expect(moved.Prompt).To(BeNil())
		Expect(moved.NextStages).To(BeNil())
		Expect(moved.Handoff).NotTo(BeNil())
		Expect(moved.Handoff.ToAgent).To(Equal("reviewer"))
		Expect(moved.Agent.Name).To(HaveValue(Equal("developer")))
		Expect(command("ticket", "show", id)).NotTo(ContainSubstring("DESTINATION-ONLY-INSTRUCTIONS"))
		Expect(awfContainer.Stop(ctx, nil)).To(Succeed())
		Expect(awfContainer.Start(ctx)).To(Succeed())
		var saved api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "show", id, "-o", "json")), &saved)).To(Succeed())
		Expect(saved.Stage).To(HaveValue(Equal("verify")))
		Expect(saved.Handoff.Id).To(Equal(moved.Handoff.Id))
	})

	It("provides instructions and rejects invalid ticket requests", func() {
		apply("workflow")
		id := create()
		command("ticket", "transition", id)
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
		apply("workflow")
		id := create()
		data := []byte("A report with binary content\x00and a newline\n")
		Expect(copyData(data, "/tmp/report.txt", 0644)).To(Succeed())
		var attachment api.Attachment
		Expect(json.Unmarshal([]byte(command("ticket", "attachment", "upload", id, "/tmp/report.txt", "--commit", "abc123", "-o", "json")), &attachment)).To(Succeed())
		Expect(attachment.Filename).To(Equal("report.txt"))
		Expect(attachment.Size).To(Equal(int64(len(data))))
		Expect(attachment.Stage).To(HaveValue(Equal("backlog")))
		Expect(attachment.Commit).To(HaveValue(Equal("abc123")))
		var list []api.Attachment
		Expect(json.Unmarshal([]byte(command("ticket", "attachment", "list", id, "-o", "json")), &list)).To(Succeed())
		Expect(list).To(HaveLen(1))
		Expect(list[0].Id).To(Equal(attachment.Id))
		command("ticket", "transition", id)
		var second api.Attachment
		Expect(json.Unmarshal([]byte(command("ticket", "attachment", "upload", id, "/tmp/report.txt", "-o", "json")), &second)).To(Succeed())
		Expect(second.Stage).To(HaveValue(Equal("design")))
		Expect(json.Unmarshal([]byte(command("ticket", "attachment", "list", id, "-o", "json")), &list)).To(Succeed())
		Expect(list).To(HaveLen(2))
		Expect(list[0].Stage).To(HaveValue(Equal("backlog")))
		Expect(list[1].Stage).To(HaveValue(Equal("design")))
		command("ticket", "attachment", "delete", id, strconv.FormatInt(second.Id, 10))
		aid := strconv.FormatInt(attachment.Id, 10)
		command("ticket", "attachment", "download", id, aid, "--file", "/tmp/download.txt")
		reader, err := container.CopyFileFromContainer(ctx, sandboxPath("/tmp/download.txt"))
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
	It("archives tickets in any stage and keeps their history across a server restart", Label("restart"), func() {
		apply("workflow")
		abandoned := create()
		var result api.ArchiveResult
		Expect(json.Unmarshal([]byte(command("ticket", "archive", abandoned, "-o", "json")), &result)).To(Succeed())
		Expect(result.Changed).To(BeTrue())
		Expect(result.Ticket.Stage).To(HaveValue(Equal("backlog")))
		Expect(result.Ticket.Status).To(Equal(api.TicketStatusArchived))
		command("ticket", "delete", abandoned)
		code, _ := run("ticket", "show", abandoned)
		Expect(code).NotTo(Equal(0))
		id := create()
		command("ticket", "transition", id)
		command("ticket", "transition", id)
		Expect(json.Unmarshal([]byte(command("ticket", "archive", id, "-o", "json")), &result)).To(Succeed())
		Expect(result.Changed).To(BeTrue())
		Expect(result.Ticket.ArchivedAt).NotTo(BeNil())
		Expect(result.WorkspaceArchive.Status).To(Equal("not_linked"))
		Expect(awfContainer.Stop(ctx, nil)).To(Succeed())
		Expect(awfContainer.Start(ctx)).To(Succeed())
		Expect(json.Unmarshal([]byte(command("ticket", "archive", id, "-o", "json")), &result)).To(Succeed())
		Expect(result.Changed).To(BeFalse())
		Expect(result.Ticket.ArchivedAt).NotTo(BeNil())
		code, _ = run("ticket", "transition", id)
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
		Expect(copyData([]byte(updated), "/tmp/updated.yaml", 0644)).To(Succeed())
		command("apply", "-f", "/tmp/updated.yaml")
		command("ticket", "transition", id)
		Expect(command("ticket", "instructions", id)).To(ContainSubstring("Write a detailed design."))
		Expect(copyData([]byte("invalid: ["), "/tmp/invalid.yaml", 0644)).To(Succeed())
		code, _ := run("apply", "-f", "/tmp/invalid.yaml")
		Expect(code).NotTo(Equal(0))
		Expect(command("project", "show", "integration")).To(ContainSubstring("Write a detailed design."))
	})
	It("advances to the first stage without a target", func() {
		apply("human")
		id := create()
		command("ticket", "transition", id)
		var ticket api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "show", "-o", "json", id)), &ticket)).To(Succeed())
		Expect(ticket.Stage).To(HaveValue(Equal("design")))
		code, _ := run("ticket", "accept", id)
		Expect(code).NotTo(Equal(0))
	})

	It("blocks for human approval and completes after acceptance", Label("restart"), func() {
		apply("human")
		id := create()
		command("ticket", "transition", id)
		code, output := run("ticket", "transition", "-o", "json", id)
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("waiting_for_human"))
		var ticket api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "show", "-o", "json", id)), &ticket)).To(Succeed())
		Expect(ticket.Stage).To(HaveValue(Equal("design")))
		Expect(ticket.HumanGates).NotTo(BeNil())
		Expect(*ticket.HumanGates).To(HaveLen(1))
		Expect(awfContainer.Stop(ctx, nil)).To(Succeed())
		Expect(awfContainer.Start(ctx)).To(Succeed())
		gate := (*ticket.HumanGates)[0]
		Expect(gate.Status).To(Equal("pending"))
		code, _ = run("ticket", "transition", id)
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
		Expect(json.Unmarshal([]byte(command("ticket", "transition", "-o", "json", id)), &ticket)).To(Succeed())
		Expect(ticket.Stage).To(HaveValue(Equal("done")))
	})

})

func createStandalone(command func(...string) string) string {
	var ticket api.Ticket
	Expect(json.Unmarshal([]byte(command("ticket", "create", "--title", "Attachment ticket", "-o", "json")), &ticket)).To(Succeed())
	return strconv.FormatInt(ticket.Id, 10)
}

func execInContainer(ctx context.Context, container testcontainers.Container, args ...string) (int, string, error) {
	code, reader, err := container.Exec(ctx, args, tc_exec.Multiplexed())
	if err != nil {
		return code, "", err
	}
	output, err := io.ReadAll(reader)
	return code, string(output), err
}

func projectIDForPath(ctx context.Context, container testcontainers.Container, path string) (string, error) {
	code, output, err := execInContainer(ctx, container, "paseo", "project", "ls", "--json")
	if err != nil {
		return "", err
	}
	if code != 0 {
		return "", fmt.Errorf("project list exited %d: %s", code, output)
	}
	var projects []struct {
		ProjectID string `json:"projectId"`
		Path      string `json:"path"`
	}
	if err := json.Unmarshal([]byte(output), &projects); err != nil {
		return "", err
	}
	for _, p := range projects {
		if p.Path == path {
			return p.ProjectID, nil
		}
	}
	return "", nil
}

// deleteOwnedProject also handles partial setup where project creation succeeded
// but its response was lost. The path must be a test-owned, per-spec location.
func deleteOwnedProject(ctx context.Context, container testcontainers.Container, path, id string) error {
	if id == "" {
		var err error
		id, err = projectIDForPath(ctx, container, path)
		if err != nil {
			return err
		}
	}
	if id == "" {
		return nil
	}
	code, output, err := execInContainer(ctx, container, "paseo", "project", "delete", id, "--json")
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("project delete exited %d: %s", code, output)
	}
	return nil
}

// removeOwnedWorktrees only removes worktrees recorded by a spec-owned Git
// repository and beneath the test runtime's dedicated worktree root.
func removeOwnedWorktrees(ctx context.Context, container testcontainers.Container, repo string) error {
	code, _, err := execInContainer(ctx, container, "test", "-d", repo+"/.git")
	if err != nil {
		return err
	}
	if code != 0 {
		return nil
	} // setup failed before git init
	code, output, err := execInContainer(ctx, container, "git", "-C", repo, "worktree", "list", "--porcelain")
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("worktree list exited %d: %s", code, output)
	}
	for _, line := range strings.Split(output, "\n") {
		if !strings.HasPrefix(line, "worktree ") {
			continue
		}
		path := strings.TrimPrefix(line, "worktree ")
		if path == repo {
			continue
		}
		if !strings.HasPrefix(filepath.Clean(path), "/test/worktrees/") {
			return fmt.Errorf("refusing to remove non-test worktree %q", path)
		}
		code, _, err := execInContainer(ctx, container, "test", "-e", path)
		if err != nil {
			return err
		}
		if code != 0 {
			continue
		}
		code, output, err = execInContainer(ctx, container, "git", "-C", repo, "worktree", "remove", "--force", path)
		if err != nil {
			return err
		}
		if code != 0 {
			return fmt.Errorf("worktree remove exited %d: %s", code, output)
		}
	}
	return nil
}
