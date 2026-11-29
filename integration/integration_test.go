//go:build integration

package integration_test

import (
	"agency/internal/api"
	"agency/internal/auth"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	paseo "github.com/jakubdyszkiewicz/paseo-go-sdk"
	"github.com/jakubdyszkiewicz/paseo-go-sdk/protocol"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/testcontainers/testcontainers-go"
	tc_exec "github.com/testcontainers/testcontainers-go/exec"
	"github.com/testcontainers/testcontainers-go/network"
	"github.com/testcontainers/testcontainers-go/wait"
)

// quietWindow is how long a spec watches that nothing happens. The stack runs
// with agent-state, retro-notify and GitHub-poll intervals of 1s or less
// (integration/compose.yaml), so several of those intervals fit in it.
const quietWindow = 2500 * time.Millisecond

func TestIntegration(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Agency integration suite")
}

type suiteState struct{ Image, AgencyImage, Container, ContainerID, AgencyContainer, AgencyContainerID, PaseoEndpoint string }

var suite suiteState

// The mise integration task starts one disposable stack and gives each Ginkgo
// worker its identity. Tests only attach after checking the exact container ID.
var _ = BeforeSuite(func() {
	suite = suiteState{
		Image:             os.Getenv("AGENCY_INTEGRATION_IMAGE"),
		AgencyImage:       os.Getenv("AGENCY_INTEGRATION_AGENCY_IMAGE"),
		Container:         os.Getenv("AGENCY_INTEGRATION_CONTAINER"),
		ContainerID:       os.Getenv("AGENCY_INTEGRATION_CONTAINER_ID"),
		AgencyContainer:   os.Getenv("AGENCY_INTEGRATION_AGENCY_CONTAINER"),
		AgencyContainerID: os.Getenv("AGENCY_INTEGRATION_AGENCY_CONTAINER_ID"),
		PaseoEndpoint:     os.Getenv("AGENCY_INTEGRATION_PASEO_ENDPOINT"),
	}
	Expect(suite.Image).NotTo(BeEmpty(), "run the suite with mise run integration")
	Expect(suite.AgencyImage).NotTo(BeEmpty(), "run the suite with mise run integration")
	Expect(suite.Container).NotTo(BeEmpty(), "run the suite with mise run integration")
	Expect(suite.ContainerID).NotTo(BeEmpty(), "run the suite with mise run integration")
	Expect(suite.AgencyContainer).NotTo(BeEmpty(), "run the suite with mise run integration")
	Expect(suite.AgencyContainerID).NotTo(BeEmpty(), "run the suite with mise run integration")
	Expect(suite.PaseoEndpoint).NotTo(BeEmpty(), "run the suite with mise run integration")
})

var _ = Describe("the CLI against a running server", func() {
	var container testcontainers.Container
	var agencyContainer testcontainers.Container
	var ctx context.Context
	var testDir, projectName, runtimeName, paseoProjectID, projectKey string
	isolated := false
	// paseoEndpoint is this spec's daemon, resolved on every call because an
	// isolated runtime gets a new host port when its container restarts.
	paseoEndpoint := func() string {
		if !isolated {
			return suite.PaseoEndpoint
		}
		endpoint, err := container.PortEndpoint(ctx, "6767/tcp", "")
		Expect(err).NotTo(HaveOccurred())
		return endpoint
	}
	type inspected struct {
		ID, Cwd, Provider string
		ParentAgentId     *string
	}
	inspectAgent := func(id string) inspected {
		var a inspected
		Expect(withPaseo(paseoEndpoint(), func(ctx context.Context, c *paseo.Client) error {
			agent, err := c.FetchAgent(ctx, id)
			if err == nil {
				a = inspected{ID: agent.Id, Cwd: agent.Cwd, Provider: agent.Provider}
				if parent, ok := paseo.Value(agent.Labels)[paseo.ParentAgentIDLabel]; ok {
					a.ParentAgentId = &parent
				}
			}
			return err
		})).To(Succeed())
		return a
	}
	agentsWithLabel := func(key, value string) []string {
		var ids []string
		Expect(withPaseo(paseoEndpoint(), func(ctx context.Context, c *paseo.Client) error {
			agents, err := c.ListAgents(ctx, paseo.AgentFilter{Labels: map[string]string{key: value}})
			for _, a := range agents {
				ids = append(ids, a.Id)
			}
			return err
		})).To(Succeed())
		return ids
	}
	type activeWorkspace struct{ ID, Cwd string }
	activeWorkspaces := func(background bool) []activeWorkspace {
		var out []activeWorkspace
		Expect(withPaseo(paseoEndpoint(), func(ctx context.Context, c *paseo.Client) error {
			workspaces, err := c.ListWorkspaces(ctx, paseo.WorkspaceFilter{IncludeBackground: background})
			for _, w := range workspaces {
				out = append(out, activeWorkspace{ID: w.Id, Cwd: paseo.Value(w.WorkspaceDirectory)})
			}
			return err
		})).To(Succeed())
		return out
	}
	// agentTimeline is the agent's conversation as text, like `paseo logs`.
	agentTimeline := func(id string) string {
		var text string
		Expect(withPaseo(paseoEndpoint(), func(ctx context.Context, c *paseo.Client) error {
			timeline, err := c.FetchAgentTimeline(ctx, protocol.FetchAgentTimelineRequestMessage{
				AgentId: id, Direction: paseo.Ptr(protocol.FetchAgentTimelineRequestMessageDirectionTail), Limit: paseo.Ptr(0),
				Projection: paseo.Ptr(protocol.FetchAgentTimelineRequestMessageProjectionProjected),
			})
			if err == nil {
				text = renderTimeline(timeline.Payload.Entries)
			}
			return err
		})).To(Succeed())
		return text
	}
	BeforeEach(func() {
		ctx = context.Background()
		bytes := make([]byte, 8)
		_, err := rand.Read(bytes)
		Expect(err).NotTo(HaveOccurred())
		suffix := hex.EncodeToString(bytes)
		projectName, runtimeName = "integration-"+suffix, "runtime-"+suffix
		testDir = "/test/specs/" + suffix
		paseoProjectID, projectKey = "", ""
		isolated = false
		proxied := false
		for _, label := range CurrentSpecReport().Labels() {
			switch label {
			case "restart":
				isolated = true
			case "paseo-proxy":
				// Agency reaches Paseo through testdata/paseo-proxy.mjs, which lets
				// the spec hold or drop the daemon's answer to an agent launch.
				isolated, proxied = true, true
			}
		}
		container = nil
		agencyContainer = nil
		if isolated {
			nw, networkErr := network.New(ctx)
			Expect(networkErr).NotTo(HaveOccurred())
			DeferCleanup(func() { Expect(nw.Remove(context.Background())).To(Succeed()) })
			paseoHost := "paseo:6767"
			if proxied {
				paseoHost = "paseo:6868"
			}
			agencyContainer, err = testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
				ContainerRequest: testcontainers.ContainerRequest{
					Image: suite.Image, Entrypoint: []string{"/usr/bin/tini", "-g", "--", "/usr/local/bin/agency"}, Cmd: []string{"serve"},
					Env:      map[string]string{"AGENCY_SIGNING_KEY": os.Getenv("AGENCY_INTEGRATION_SIGNING_KEY"), "AGENCY_SERVER_ADDR": "0.0.0.0:8080", "AGENCY_SERVER_DB_PATH": "/tmp/agency.db", "AGENCY_SERVER_PASEO_HOST": paseoHost, "AGENCY_SERVER_ADVERTISED_URL": "http://agency:8080", "AGENCY_SERVER_GITHUB_TOKEN": "integration-token", "AGENCY_SERVER_GITHUB_POLL_INTERVAL": "1s", "AGENCY_SERVER_AGENT_STATE_INTERVAL": "250ms", "AGENCY_SERVER_AGENT_IDLE_GRACE": "1s", "AGENCY_SERVER_RETRO_NOTIFY_DELAY": "1s"},
					Files:    []testcontainers.ContainerFile{{HostFilePath: "testdata/fake-gh", ContainerFilePath: "/usr/local/bin/gh", FileMode: 0o755}},
					Networks: []string{nw.Name}, NetworkAliases: map[string][]string{nw.Name: {"agency"}},
					WaitingFor: wait.ForExec([]string{"node", "-e", `fetch("http://127.0.0.1:8080/api/v1/board").then(r=>{if(r.status!==401)process.exit(1)}).catch(()=>process.exit(1))`}).WithStartupTimeout(60 * time.Second),
				}, Started: true,
			})
			Expect(err).NotTo(HaveOccurred())
			DeferCleanup(func() { Expect(agencyContainer.Terminate(context.Background())).To(Succeed()) })
			container, err = testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
				ContainerRequest: testcontainers.ContainerRequest{Image: suite.Image, Env: map[string]string{"AGENCY_SERVER": "http://agency:8080", "AGENCY_TOKEN": os.Getenv("AGENCY_INTEGRATION_TOKEN"), "PASEO_HOSTNAMES": "paseo"}, Networks: []string{nw.Name}, NetworkAliases: map[string][]string{nw.Name: {"paseo"}}, ExposedPorts: []string{"6767/tcp"}, WaitingFor: wait.ForExec([]string{"test", "-f", "/test/ready.json"}).WithStartupTimeout(120 * time.Second)}, Started: true,
			})
			if err == nil && proxied {
				err = startPaseoProxy(ctx, container)
				DeferCleanup(func() {
					if CurrentSpecReport().Failed() {
						_, log, _ := execInContainer(context.Background(), container, "cat", "/test/proxy/log")
						fmt.Fprintf(GinkgoWriter, "Paseo proxy log:\n%s\n", log)
					}
				})
			}
		} else {
			container, err = testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
				ContainerRequest: testcontainers.ContainerRequest{Name: suite.Container, Image: suite.Image}, Reuse: true,
			})
			if err == nil {
				agencyContainer, err = testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
					ContainerRequest: testcontainers.ContainerRequest{Name: suite.AgencyContainer, Image: suite.AgencyImage}, Reuse: true,
				})
				if err == nil && agencyContainer.GetContainerID() != suite.AgencyContainerID {
					err = fmt.Errorf("shared Agency container changed: expected %s, got %s", suite.AgencyContainerID, agencyContainer.GetContainerID())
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
						// The daemon logs JSON lines by the thousand; the end of
						// the log is what belongs to the failure.
						data, _ := io.ReadAll(logs)
						_ = logs.Close()
						lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
						if len(lines) > 60 {
							fmt.Fprintf(GinkgoWriter, "runtime container log: last 60 of %d lines\n", len(lines))
							lines = lines[len(lines)-60:]
						}
						fmt.Fprintln(GinkgoWriter, strings.Join(lines, "\n"))
					}
				}
				if isolated {
					Expect(container.Terminate(context.Background())).To(Succeed())
					return
				}
				// A finished spec leaves its tickets, worktrees and agents
				// behind on purpose: every spec uses its own project, ticket
				// and directory names, the stack is torn down after the run,
				// and deleting a ticket fails while a handoff or verification
				// is still in flight, which hid the spec's real failure. Only
				// what other specs can see through the shared daemon (its
				// project list) and the shared filesystem is removed.
				var cleanupErrors []string
				// Recover the project by its unique path if setup failed after
				// registration but before returning or parsing the project ID.
				if err := deleteOwnedProject(paseoEndpoint(), testDir+"/project", paseoProjectID); err != nil {
					cleanupErrors = append(cleanupErrors, fmt.Sprintf("Paseo project: %v", err))
				}
				code, output, err := execInContainer(context.Background(), container, "rm", "-rf", testDir)
				if err != nil || code != 0 {
					cleanupErrors = append(cleanupErrors, fmt.Sprintf("temporary files: %v %s", err, output))
				}
				if len(cleanupErrors) == 0 {
					return
				}
				message := "CLEANUP FAILED (after the spec body; not the spec's own result): " + strings.Join(cleanupErrors, "; ")
				if len(message) > 400 {
					message = message[:400] + "…"
				}
				if CurrentSpecReport().Failed() {
					// Keep the spec's own failure as the reported one.
					fmt.Fprintln(GinkgoWriter, message)
					return
				}
				Fail(message)
			})
		}
		Expect(err).NotTo(HaveOccurred())
		if !isolated {
			Expect(container.GetContainerID()).To(Equal(suite.ContainerID), "must attach to the Compose-owned runtime")
		}
		script := `set -eu; mkdir -p "$1/project"; git init -q -b main "$1/project"; printf 'integration fixture\n' > "$1/project/README.md"; git -C "$1/project" add README.md; git -C "$1/project" -c user.name=Agency-Test -c user.email=agency-test@example.invalid commit -qm fixture`
		code, output, err := execInContainer(ctx, container, "sh", "-c", script, "sh", testDir)
		Expect(err).NotTo(HaveOccurred())
		Expect(code).To(Equal(0), output)
		paseoProjectID, projectKey = addPaseoProject(paseoEndpoint(), testDir+"/project")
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
		// Specs run in parallel against one shared runtime container. A file
		// outside the spec's own directory can be overwritten by another spec
		// between writing and using it, so a spec writes only to its own.
		target := sandboxPath(path)
		if !strings.HasPrefix(target, testDir+"/") {
			return fmt.Errorf("%s is shared by parallel specs; write spec files under /tmp/, which maps to the spec's own directory %s", path, testDir)
		}
		return container.CopyToContainer(ctx, data, target, mode)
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
		code, reader, err := container.Exec(ctx, append([]string{"agency"}, args...), tc_exec.Multiplexed())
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
		code, output, err := execInContainer(ctx, container, "env", "AGENCY_TOKEN=", "agency", "ticket", "show", id)
		Expect(err).NotTo(HaveOccurred())
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("401"))
		code, output, err = execInContainer(ctx, container, "env", "AGENCY_TOKEN=not-a-token", "agency", "ticket", "show", id)
		Expect(err).NotTo(HaveOccurred())
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("401"))
		code, output, err = execInContainer(ctx, container, "env", "AGENCY_SIGNING_KEY="+os.Getenv("AGENCY_INTEGRATION_SIGNING_KEY"), "agency", "token", "issue", "--name", "readonly", "--scope", "tickets:read")
		Expect(err).NotTo(HaveOccurred())
		Expect(code).To(Equal(0), output)
		credential := "AGENCY_TOKEN=" + strings.TrimSpace(output)
		code, output, err = execInContainer(ctx, container, "env", credential, "agency", "ticket", "show", id)
		Expect(err).NotTo(HaveOccurred())
		Expect(code).To(Equal(0), output)
		code, output, err = execInContainer(ctx, container, "env", credential, "agency", "ticket", "delete", id)
		Expect(err).NotTo(HaveOccurred())
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("403"))
	})
	It("does not serve documentation, answering like any unknown path, and keeps the API authenticated", func() {
		script := `const base = process.env.AGENCY_SERVER;
const unknown = await fetch(base + "/no-such-path", {redirect: "manual"});
for (const path of ["/", "/docs/", "/docs/openapi.json"]) {
  const res = await fetch(base + path, {redirect: "manual"});
  if (res.status !== unknown.status || res.status === 200 || res.headers.has("location")) { console.error(path, res.status, unknown.status); process.exit(1); }
}
const api = await fetch(base + "/api/v1/board");
if (api.status !== 401) { console.error("api", api.status); process.exit(1); }`
		code, output, err := execInContainer(ctx, container, "node", "--input-type=module", "-e", script)
		Expect(err).NotTo(HaveOccurred())
		Expect(code).To(Equal(0), output)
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
			token, err := auth.Sign([]byte(os.Getenv("AGENCY_INTEGRATION_SIGNING_KEY")), auth.Claims{Issuer: auth.Issuer, Audience: auth.Audience, Subject: auth.Subject("project", runtimeName, "ticket", id, "agent", name), Role: "project_agent", Scope: "ticket:read ticket:transition", SessionID: binding, IssuedAt: now.Unix(), ExpiresAt: now.Add(time.Hour).Unix(), ID: "integration-agent-test"})
			Expect(err).NotTo(HaveOccurred())
			return "AGENCY_TOKEN=" + token
		}
		developer := issueAgentToken("developer", receipt.DispatchId)
		code, output, err := execInContainer(ctx, container, "env", developer, "agency", "ticket", "show", id)
		Expect(err).NotTo(HaveOccurred())
		Expect(code).To(Equal(0), output)
		code, output, err = execInContainer(ctx, container, "env", developer, "agency", "ticket", "show", otherID)
		Expect(err).NotTo(HaveOccurred())
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("403"))
		command("ticket", "transition", id)
		command("ticket", "transition", id)
		var assigned api.Ticket
		Eventually(func() bool {
			assigned = getTicket(id)
			return assigned.Handoff != nil && assigned.Handoff.Status == "sent"
		}, 60*time.Second, 200*time.Millisecond).Should(BeTrue())
		code, output, err = execInContainer(ctx, container, "env", developer, "agency", "ticket", "show", id)
		Expect(err).NotTo(HaveOccurred())
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("403"))
		code, output, err = execInContainer(ctx, container, "env", developer, "agency", "ticket", "retro", "submit", id, "-m", "released")
		Expect(err).NotTo(HaveOccurred())
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("403"))
		tester := issueAgentToken("tester", assigned.Handoff.Id)
		code, output, err = execInContainer(ctx, container, "env", tester, "agency", "ticket", "show", id)
		Expect(err).NotTo(HaveOccurred())
		Expect(code).To(Equal(0), output)
	})
	It("isolates concurrent projects, tickets and Paseo workspaces", func() {
		otherPath := testDir + "/other/project"
		otherID := ""
		DeferCleanup(func() {
			Expect(deleteOwnedProject(paseoEndpoint(), otherPath, otherID)).To(Succeed())
		})
		script := `set -eu; mkdir -p "$1"; git init -q -b main "$1"; printf 'second fixture\n' > "$1/README.md"; git -C "$1" add README.md; git -C "$1" -c user.name=Agency-Test -c user.email=agency-test@example.invalid commit -qm fixture`
		code, output, err := execInContainer(ctx, container, "sh", "-c", script, "sh", otherPath)
		Expect(err).NotTo(HaveOccurred())
		Expect(code).To(Equal(0), output)
		var otherKey string
		otherID, otherKey = addPaseoProject(paseoEndpoint(), otherPath)
		Expect(otherID).NotTo(Equal(paseoProjectID))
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
				code, output, err := execInContainer(ctx, container, "agency", "ticket", "create", "--project", name, "--workflow", "feature", "--title", "Concurrent project", "-o", "json")
				createResults <- result{i, code, output, err}
			}(i, name)
		}
		tickets := make([]api.Ticket, 2)
		var creates []result
		for range 2 {
			creates = append(creates, <-createResults)
		}
		for _, r := range creates {
			if r.err == nil && r.code == 0 {
				_ = json.Unmarshal([]byte(r.output), &tickets[r.index])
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
				code, output, err := execInContainer(ctx, container, "agency", "ticket", "dispatch", strconv.FormatInt(id, 10), "-o", "json")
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
		Expect(deleteOwnedProject(paseoEndpoint(), otherPath, "")).To(Succeed())
		Expect(removeOwnedWorktrees(ctx, container, otherPath)).To(Succeed())
		code, _, err = execInContainer(ctx, container, "test", "-e", receipts[1].Workspace.Directory)
		Expect(err).NotTo(HaveOccurred())
		Expect(code).NotTo(Equal(0), "second project's worktree should be removed")
		code, _, err = execInContainer(ctx, container, "test", "-d", receipts[0].Workspace.Directory)
		Expect(err).NotTo(HaveOccurred())
		Expect(code).To(Equal(0), "first project's worktree must remain")
		remaining, err := projectIDForPath(paseoEndpoint(), otherPath)
		Expect(err).NotTo(HaveOccurred())
		Expect(remaining).To(BeEmpty())
		otherID = ""
	})
	It("finishes a verification and advances the ticket after the transition client disconnects", func() {
		fixture, err := os.ReadFile("testdata/runtime.yaml")
		Expect(err).NotTo(HaveOccurred())
		workflow := strings.ReplaceAll(string(fixture), "PROJECT_KEY", projectKey)
		workflow = strings.Replace(workflow, "          prompt: Implement the change.\n", "          prompt: Implement the change.\n          verification:\n            execution: worker-workspace\n            checks:\n              - name: tests\n                kind: command\n                command: {run: 'sleep 8', timeout: 1m}\n", 1)
		Expect(copyData([]byte(workflow), "/test/runtime.yaml", 0644)).To(Succeed())
		command("apply", "-f", "/test/runtime.yaml")
		var ticket api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "create", "--project", "runtime", "--workflow", "feature", "--title", "Disconnected checks", "-o", "json")), &ticket)).To(Succeed())
		id := strconv.FormatInt(ticket.Id, 10)
		command("ticket", "dispatch", id, "-o", "json")
		command("ticket", "transition", id)
		Expect(getTicket(id).Stage).To(HaveValue(Equal("implement")))
		// An agent's shell tool times out and kills the CLI 3 seconds into the check.
		code, output, err := execInContainer(ctx, container, "timeout", "-s", "KILL", "3", "agency", "ticket", "transition", id)
		Expect(err).NotTo(HaveOccurred())
		Expect(code).To(Equal(137), output)
		script := `const r = await fetch(process.env.AGENCY_SERVER + "/api/v1/tickets/" + process.argv[1] + "/verifications", {headers:{authorization:"Bearer "+process.env.AGENCY_TOKEN}}); const body = await r.text(); if (!r.ok) { console.error(body); process.exit(1); } console.log(body);`
		var latest api.VerificationResult
		Eventually(func() string {
			var history api.VerificationList
			Expect(json.Unmarshal([]byte(runtimeCommand("node", "--input-type=module", "-e", script, id)), &history)).To(Succeed())
			Expect(history).To(HaveLen(1))
			latest = history[0]
			return latest.Status
		}, 60*time.Second, 200*time.Millisecond).ShouldNot(Equal("running"))
		Expect(latest.Error).To(BeNil(), "a client disconnect must not fail the verification")
		Expect(latest.Status).To(Equal("passed"))
		Expect(*latest.Checks).To(HaveLen(1))
		Expect((*latest.Checks)[0].Status).To(Equal("passed"))
		Expect(getTicket(id).Stage).To(HaveValue(Equal("testing")))
		// The passed attempt starts the handoff as usual.
		Eventually(func() bool { t := getTicket(id); return t.Handoff != nil && t.Handoff.Status == "sent" }, 60*time.Second, 200*time.Millisecond).Should(BeTrue())
	})
	It("reports the ticket as working while Agency verifies a transition the idle agent left running", func() {
		fixture, err := os.ReadFile("testdata/runtime.yaml")
		Expect(err).NotTo(HaveOccurred())
		workflow := strings.ReplaceAll(string(fixture), "PROJECT_KEY", projectKey)
		// The check runs until the spec releases it, so the agent is idle
		// for longer than the idle grace while Agency verifies.
		workflow = strings.Replace(workflow, "          prompt: Design the change.\n", "          prompt: Design the change.\n          verification:\n            execution: worker-workspace\n            checks:\n              - name: integration\n                kind: command\n                command: {run: 'while [ ! -f release-check ]; do sleep 0.2; done', timeout: 2m}\n", 1)
		Expect(copyData([]byte(workflow), "/test/runtime.yaml", 0644)).To(Succeed())
		command("apply", "-f", "/test/runtime.yaml")
		var ticket api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "create", "--project", "runtime", "--workflow", "feature", "--title", "Verifying", "-o", "json")), &ticket)).To(Succeed())
		id := strconv.FormatInt(ticket.Id, 10)
		command("ticket", "dispatch", id, "-o", "json")
		// The mock agent ends its turn in design without moving the ticket.
		Eventually(func() api.TicketStatus { return getTicket(id).Status }, 60*time.Second, 500*time.Millisecond).Should(Equal(api.TicketStatusAwaitingInput))
		var cwd string
		for _, w := range activeWorkspaces(false) {
			if w.ID == *getTicket(id).Agent.WorkspaceId {
				cwd = w.Cwd
			}
		}
		Expect(cwd).NotTo(BeEmpty())
		type outcome struct {
			code   int
			output string
		}
		transitioned, finished := make(chan outcome, 1), make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(finished)
			code, output := run("ticket", "transition", id)
			transitioned <- outcome{code, output}
		}()
		// Release the check on failure too: a running verification blocks
		// deleting the ticket.
		DeferCleanup(func() {
			_, _, _ = execInContainer(context.Background(), container, "touch", cwd+"/release-check")
			select {
			case <-finished:
			case <-time.After(60 * time.Second):
			}
		})
		status := func(t api.Ticket) string {
			reason := ""
			if t.StatusReason != nil {
				reason = *t.StatusReason
			}
			return string(t.Status) + ": " + reason
		}
		verifying := HavePrefix("working: Agency is verifying design → implement")
		Eventually(func() string { return status(getTicket(id)) }, 30*time.Second, 250*time.Millisecond).Should(verifying)
		// The agent stays idle past the grace and the ticket keeps working.
		Consistently(func() string { return status(getTicket(id)) }, quietWindow, 250*time.Millisecond).Should(verifying)
		current := getTicket(id)
		Expect(current.Verification.Status).To(Equal("running"))
		Expect(current.AgentState.State).To(Equal(api.AgentStateStateIdle))
		var board api.Board
		Expect(json.Unmarshal([]byte(command("ticket", "list", "-o", "json")), &board)).To(Succeed())
		listed := ""
		for _, t := range *board.Tickets {
			if t.Id == ticket.Id {
				listed = status(t)
			}
		}
		Expect(listed).To(verifying)
		runtimeCommand("touch", cwd+"/release-check")
		var done outcome
		Eventually(transitioned, 60*time.Second).Should(Receive(&done))
		Expect(done.code).To(Equal(0), done.output)
		Expect(done.output).To(ContainSubstring("from design to implement"))
		Expect(getTicket(id).Stage).To(HaveValue(Equal("implement")))
	})
	It("launches a Paseo agent through the server API", func() {
		fixture, err := os.ReadFile("testdata/runtime.yaml")
		Expect(err).NotTo(HaveOccurred())
		Expect(copyData([]byte(strings.ReplaceAll(string(fixture), "PROJECT_KEY", projectKey)), "/test/runtime.yaml", 0644)).To(Succeed())
		command("apply", "-f", "/test/runtime.yaml")
		var ticket api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "create", "--project", "runtime", "--workflow", "feature", "--title", "API dispatch", "-o", "json")), &ticket)).To(Succeed())
		script := `const r = await fetch(process.env.AGENCY_SERVER + "/api/v1/tickets/" + process.argv[1] + "/dispatch", {method:"POST",headers:{"content-type":"application/json","authorization":"Bearer "+process.env.AGENCY_TOKEN},body:JSON.stringify({server_url:process.env.AGENCY_SERVER,base:"main"})}); const body = await r.text(); if (!r.ok) { console.error(body); process.exit(1); } console.log(body);`
		var receipt api.LaunchDispatchReceipt
		Expect(json.Unmarshal([]byte(runtimeCommand("node", "--input-type=module", "-e", script, strconv.FormatInt(ticket.Id, 10))), &receipt)).To(Succeed())
		Expect(receipt.TicketId).To(Equal(ticket.Id))
		Expect(receipt.AgentId).NotTo(BeEmpty())
		Expect(getTicket(strconv.FormatInt(ticket.Id, 10)).Agent.AgentId).To(Equal(receipt.AgentId))
	})
	// proxyMode sets what testdata/paseo-proxy.mjs does with the daemon's answer
	// to an agent launch in a paseo-proxy spec.
	proxyMode := func(mode string) {
		runtimeCommand("sh", "-c", `printf %s "$1" > /test/proxy/mode`, "sh", mode)
	}
	// dispatchLabels returns the labels of the active agents Paseo launched for
	// the ticket, read directly from the daemon.
	dispatchLabels := func(id string) []map[string]string {
		var labels []map[string]string
		Expect(withPaseo(paseoEndpoint(), func(ctx context.Context, c *paseo.Client) error {
			agents, err := c.ListAgents(ctx, paseo.AgentFilter{Labels: map[string]string{"agency-ticket": id}})
			for _, a := range agents {
				l := paseo.Value(a.Labels)
				l["id"] = a.Id
				labels = append(labels, l)
			}
			return err
		})).To(Succeed())
		return labels
	}
	createRuntimeTicket := func(title string) string {
		fixture, err := os.ReadFile("testdata/runtime.yaml")
		Expect(err).NotTo(HaveOccurred())
		Expect(copyData([]byte(strings.ReplaceAll(string(fixture), "PROJECT_KEY", projectKey)), "/test/runtime.yaml", 0644)).To(Succeed())
		command("apply", "-f", "/test/runtime.yaml")
		var ticket api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "create", "--project", "runtime", "--workflow", "feature", "--title", title, "-o", "json")), &ticket)).To(Succeed())
		return strconv.FormatInt(ticket.Id, 10)
	}
	It("finishes a dispatch whose CLI is interrupted while Paseo launches the agent", Label("paseo-proxy"), func() {
		id := createRuntimeTicket("Interrupted dispatch")
		proxyMode("hold")
		// The lead's shell kills the CLI once Paseo has created the agent and
		// before Agency hears about it.
		script := `agency ticket dispatch "$1" & pid=$!; for i in $(seq 600); do [ -f /test/proxy/held ] && break; sleep 0.1; done; kill -9 $pid; wait $pid`
		code, output, err := execInContainer(ctx, container, "sh", "-c", script, "sh", id)
		Expect(err).NotTo(HaveOccurred())
		Expect(code).To(Equal(137), output)
		Expect(runtimeCommand("ls", "/test/proxy")).To(ContainSubstring("held"), "Paseo never answered the launch")
		var launched []map[string]string
		Eventually(func() []map[string]string { launched = dispatchLabels(id); return launched }, 30*time.Second, 200*time.Millisecond).Should(HaveLen(1))
		runtimeCommand("touch", "/test/proxy/release")
		// Agency finishes the dispatch without its client: it records the agent and
		// delivers the ticket's instructions.
		Eventually(func() string {
			if t := getTicket(id); t.Agent != nil {
				return t.Agent.AgentId
			}
			return ""
		}, 60*time.Second, 250*time.Millisecond).Should(Equal(launched[0]["id"]), "Agency never recorded the agent it launched")
		Eventually(func() string { return agentTimeline(launched[0]["id"]) }, 30*time.Second, 500*time.Millisecond).Should(ContainSubstring("action: instructions"))
		Expect(dispatchLabels(id)).To(HaveLen(1), "a second agent was launched")
	})
	It("adopts the agent of a dispatch whose launch outcome was lost", Label("paseo-proxy"), func() {
		id := createRuntimeTicket("Lost launch")
		// Paseo creates the agent, then becomes unreachable before Agency hears
		// about it.
		proxyMode("drop-down")
		code, output := run("ticket", "dispatch", id)
		Expect(code).NotTo(Equal(0), output)
		launched := dispatchLabels(id)
		Expect(launched).To(HaveLen(1), output)
		Expect(getTicket(id).Agent).To(BeNil())
		// Once Paseo is reachable again Agency finds the dispatch's agent by its
		// label and assigns it instead of launching another.
		proxyMode("pass")
		Eventually(func() string {
			if t := getTicket(id); t.Agent != nil {
				return t.Agent.AgentId
			}
			return ""
		}, 90*time.Second, 500*time.Millisecond).Should(Equal(launched[0]["id"]), "Agency never reconciled the unconfirmed dispatch")
		Eventually(func() string { return agentTimeline(launched[0]["id"]) }, 30*time.Second, 500*time.Millisecond).Should(ContainSubstring("action: instructions"))
		Expect(dispatchLabels(id)).To(HaveLen(1), "a second agent was launched")
	})
	It("shows an unconfirmed dispatch and archives the ticket and the dispatch's agent", Label("paseo-proxy"), func() {
		id := createRuntimeTicket("Abandoned dispatch")
		proxyMode("drop-down")
		code, output := run("ticket", "dispatch", id)
		Expect(code).NotTo(Equal(0), output)
		launched := dispatchLabels(id)
		Expect(launched).To(HaveLen(1), output)
		dispatchID := launched[0]["agency-dispatch"]
		Expect(dispatchID).NotTo(BeEmpty())
		// While Paseo is unreachable the outcome stays unconfirmed, and the
		// ticket says so instead of looking like an ordinary backlog ticket.
		stuck := getTicket(id)
		Expect(stuck.Status).NotTo(Equal(api.TicketStatusBacklog))
		Expect(stuck.StatusReason).To(HaveValue(ContainSubstring(dispatchID)))
		Expect(command("ticket", "show", id)).To(ContainSubstring(dispatchID))
		// Dispatching again could launch a duplicate, so it stays refused.
		code, output = run("ticket", "dispatch", id)
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("409"))
		// Archiving abandons the dispatch; its agent is archived once Paseo can
		// be reached, retrying the archive as for any unconfirmed workspace archive.
		command("ticket", "archive", id)
		Expect(getTicket(id).Status).To(Equal(api.TicketStatusArchived))
		proxyMode("pass")
		Eventually(func() []map[string]string {
			command("ticket", "archive", id)
			return dispatchLabels(id)
		}, 60*time.Second, time.Second).Should(BeEmpty(), "the dispatch's agent is still active")
		Expect(getTicket(id).Agent).To(BeNil())
	})
	It("dispatches and hands off through Paseo without access to its filesystem", func() {
		code, output, err := execInContainer(ctx, agencyContainer, "test", "!", "-e", testDir+"/project")
		Expect(err).NotTo(HaveOccurred())
		Expect(code).To(Equal(0), output)
		code, output, err = execInContainer(ctx, agencyContainer, "test", "!", "-e", "/test/paseo/projects/projects.json")
		Expect(err).NotTo(HaveOccurred())
		Expect(code).To(Equal(0), output)
		id := dispatchRuntime()
		fixture, err := os.ReadFile("testdata/runtime.yaml")
		Expect(err).NotTo(HaveOccurred())
		data := strings.ReplaceAll(string(fixture), "PROJECT_KEY", projectKey)
		data = strings.Replace(data, "          verification:\n            gates:\n              - name: acceptance", "        - name: rework\n          agent: developer\n        - name: retesting\n          agent: tester\n          verification:\n            gates:\n              - name: acceptance", 1)
		Expect(copyData([]byte(data), "/tmp/ordered-handoff.yaml", 0644)).To(Succeed())
		command("apply", "-f", "/tmp/ordered-handoff.yaml")
		initial := getTicket(id)
		Expect(initial.Agent).NotTo(BeNil())
		developer := initial.Agent.AgentId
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
		Expect(withPaseo(paseoEndpoint(), func(ctx context.Context, c *paseo.Client) error {
			return c.ArchiveAgent(ctx, waiting.Agent.AgentId)
		})).To(Succeed())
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
		Expect(copyData([]byte(data), "/tmp/ordered-handoff.yaml", 0644)).To(Succeed())
		command("apply", "-f", "/tmp/ordered-handoff.yaml")
		initial := getTicket(id)
		Expect(initial.Agent).NotTo(BeNil())
		Expect(initial.Agent.Name).To(HaveValue(Equal("developer")))
		Expect(initial.Agent.WorkspaceId).NotTo(BeNil())
		developer, workspace := initial.Agent.AgentId, *initial.Agent.WorkspaceId
		source := inspectAgent(developer)
		Expect(source.Provider).To(Equal("mock"))
		Expect(source.ParentAgentId).To(BeNil())
		Expect(source.Cwd).To(HavePrefix("/test/worktrees/"))
		Expect(source.Cwd).NotTo(Equal("/test/project"))
		code, _ := run("ticket", "dispatch", id)
		Expect(code).NotTo(Equal(0))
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
		destination := inspectAgent(tester)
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
		Expect(agentsWithLabel("agency-ticket", id)).To(HaveLen(2))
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
			return agentTimeline(tester)
		}, 30*time.Second, 500*time.Millisecond).Should(ContainSubstring("Agency human approval " + gate.Id + " was accepted"))
		command("ticket", "transition", id)
		var archived api.ArchiveResult
		Expect(json.Unmarshal([]byte(command("ticket", "archive", id, "-o", "json")), &archived)).To(Succeed())
		Expect(archived.WorkspaceArchive.Status).To(Equal("archived"))
		for _, active := range activeWorkspaces(true) {
			Expect(active.ID).NotTo(Equal(workspace))
		}
	})
	// The review specs act as the agents: they mint the credential Agency gives each
	// named session and run the real CLI against the real server and Paseo mock.
	//
	// Worker token rules (server: Store.AuthAgent). A worker token is valid only
	// while its (agent name, session binding) pair is the ticket's current,
	// unreleased agent row. The binding is the dispatch ID for the first stage
	// agent and the handoff ID of the handoff that started the session after
	// that. So:
	//   - Once a handoff to ANOTHER named agent (developer -> tester, or a
	//     reviewer's round) has been delivered, the previous agent's token gets
	//     403, not 409. Until delivery it still works. A spec that acts as the
	//     previous agent after advancing must do so before the handoff lands,
	//     or not at all; it must never race delivery. Wait for the state you
	//     need with waitForTurn (handoff status "sent" for the expected agent
	//     and purpose) before acting as the new agent, and use only that
	//     agent's token afterwards.
	//   - A reviewer's token is bound to the handoff that opened its session
	//     (the turn's Handoff.Id). Reuse that one token for every round of the
	//     review: minting a new one with a later handoff ID gets 403.
	//   - A stage agent that replies (finding reply, transition) while the
	//     reviewer's round is in progress gets 403, because the reviewer holds
	//     the current agent row. It becomes valid again after waitForTurn(id,
	//     <stage agent>, "review_result").
	//   - Tokens carry no state of their own: a 403 here is an authorization
	//     result of the server's current state, so poll the state, not the
	//     token. Use asAgent to assert a 403 and agentCommand to expect success.
	type reviewTicket struct {
		id, dir, developer, check string
		dispatch                  string
	}
	agentEnv := func(id, name, binding string) string {
		now := time.Now()
		token, err := auth.Sign([]byte(os.Getenv("AGENCY_INTEGRATION_SIGNING_KEY")), auth.Claims{Issuer: auth.Issuer, Audience: auth.Audience, Subject: auth.Subject("project", runtimeName, "ticket", id, "agent", name), Role: "project_agent", Scope: "ticket:read ticket:transition ticket:review attachments:read attachments:write", SessionID: binding, IssuedAt: now.Unix(), ExpiresAt: now.Add(time.Hour).Unix(), ID: "integration-review-" + name})
		Expect(err).NotTo(HaveOccurred())
		return "AGENCY_TOKEN=" + token
	}
	asAgent := func(env string, args ...string) (int, string) {
		code, output, err := execInContainer(ctx, container, append([]string{"env", env, "agency"}, args...)...)
		Expect(err).NotTo(HaveOccurred())
		return code, output
	}
	agentCommand := func(env string, args ...string) string {
		code, output := asAgent(env, args...)
		Expect(code).To(Equal(0), fmt.Sprintf("%v: %s", args, output))
		return output
	}
	setupReview := func(maxRounds int) reviewTicket {
		workflow := fmt.Sprintf(`apiVersion: agency/v1
kind: Project
metadata:
  project: runtime
spec:
  repository: github.com/example/project
  agentRuntime: {type: paseo, paseo: {projectKey: %s}}
  agents:
    - name: developer
      provider: {kind: mock, mock: {model: e2e-fast-stream, mode: load-test}}
      prompt: Developer standing instructions.
    - name: reviewer
      provider: {kind: mock, mock: {model: e2e-fast-stream, mode: load-test}}
      prompt: Reviewer standing instructions.
  workflows:
    feature:
      stages:
        - name: design
          agent: developer
          prompt: Write the design.
          verification:
            execution: worker-workspace
            checks:
              - name: count
                kind: command
                command: {run: 'echo ran >> %s', timeout: 20s}
            review:
              maxRounds: %d
              reviewers:
                - name: design-review
                  agent: reviewer
                  prompt: REVIEW-INSTRUCTIONS check the design.
        - name: implement
          agent: developer
          prompt: Implement the design.
`, projectKey, "/tmp/checks-"+strings.TrimPrefix(runtimeName, "runtime-")+".log", maxRounds)
		Expect(copyData([]byte(workflow), "/test/runtime.yaml", 0644)).To(Succeed())
		command("apply", "-f", "/test/runtime.yaml")
		var ticket api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "create", "--project", "runtime", "--workflow", "feature", "--title", "Reviewed design", "-o", "json")), &ticket)).To(Succeed())
		id := strconv.FormatInt(ticket.Id, 10)
		var receipt api.LaunchDispatchReceipt
		Expect(json.Unmarshal([]byte(command("ticket", "dispatch", id, "-o", "json")), &receipt)).To(Succeed())
		Expect(getTicket(id).Stage).To(HaveValue(Equal("design")))
		return reviewTicket{id: id, dir: receipt.Workspace.Directory, dispatch: receipt.DispatchId, developer: agentEnv(id, "developer", receipt.DispatchId), check: "/tmp/checks-" + strings.TrimPrefix(runtimeName, "runtime-") + ".log"}
	}
	commitWork := func(rt reviewTicket, file, text string) string {
		return strings.TrimSpace(runtimeCommand("sh", "-c", `cd "$0" && printf '%s\n' "$2" >> "$1" && git add -A && git -c user.name=Agency-Test -c user.email=agency-test@example.invalid commit -qm "update $1" && git rev-parse HEAD`, rt.dir, file, text))
	}
	waitForTurn := func(id, agent, purpose string) api.Ticket {
		var current api.Ticket
		Eventually(func() bool {
			current = getTicket(id)
			return current.Handoff != nil && current.Handoff.Status == "sent" && current.Handoff.Purpose != nil && *current.Handoff.Purpose == purpose && current.Agent != nil && current.Agent.Name != nil && *current.Agent.Name == agent
		}, 60*time.Second, 200*time.Millisecond).Should(BeTrue())
		return current
	}
	requestTransition := func(env, id string) api.VerificationError {
		code, output := asAgent(env, "ticket", "transition", id, "-o", "json")
		Expect(code).NotTo(Equal(0), output)
		var failure api.VerificationError
		Expect(json.NewDecoder(strings.NewReader(output)).Decode(&failure)).To(Succeed(), output)
		return failure
	}
	showReview := func(env, id string) api.Review {
		var review api.Review
		Expect(json.Unmarshal([]byte(agentCommand(env, "ticket", "review", "show", id, "-o", "json")), &review)).To(Succeed())
		return review
	}
	addFinding := func(env, id, severity, file, title string) {
		args := []string{"ticket", "review", "finding", "add", id, "--severity", severity, "--title", title, "-m", "Details: " + title}
		if file != "" {
			args = append(args, "--file", file, "--line", "1")
		}
		agentCommand(env, args...)
	}
	checkRuns := func(rt reviewTicket) int {
		count, err := strconv.Atoi(strings.TrimSpace(runtimeCommand("sh", "-c", `if [ -f "$0" ]; then wc -l < "$0"; else echo 0; fi`, rt.check)))
		Expect(err).NotTo(HaveOccurred())
		return count
	}
	reviewHistory := func(id string) api.ReviewList {
		script := `const r = await fetch(process.env.AGENCY_SERVER + "/api/v1/tickets/" + process.argv[1] + "/reviews", {headers:{authorization:"Bearer "+process.env.AGENCY_TOKEN}}); const body = await r.text(); if (!r.ok) { console.error(body); process.exit(1); } console.log(body);`
		var history api.ReviewList
		Expect(json.Unmarshal([]byte(runtimeCommand("node", "--input-type=module", "-e", script, id)), &history)).To(Succeed())
		return history
	}
	verificationHistory := func(env, id string) api.VerificationList {
		var history api.VerificationList
		Expect(json.Unmarshal([]byte(agentCommand(env, "ticket", "verification", "list", id, "-o", "json")), &history)).To(Succeed())
		return history
	}
	// reusedFrom finds the attempt a final attempt reused, checking that the
	// final attempt itself ran no checks.
	reusedFrom := func(history api.VerificationList) string {
		final := history[len(history)-1]
		Expect(final.Status).To(Equal("passed"))
		if final.Checks != nil {
			Expect(*final.Checks).To(BeEmpty())
		}
		Expect(final.ChecksFrom).NotTo(BeNil())
		return *final.ChecksFrom
	}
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
		var receipt api.LaunchDispatchReceipt
		Expect(json.Unmarshal([]byte(command("ticket", "dispatch", id, "-o", "json")), &receipt)).To(Succeed())
		worker := agentEnv(id, "developer", receipt.DispatchId)
		command("ticket", "transition", id)
		// The worker sees what leaving the stage verifies without reading the project.
		Expect(agentCommand(worker, "ticket", "show", id)).To(And(
			ContainSubstring("## Verification when leaving implement"),
			ContainSubstring("- tests: `test -f check-pass` (timeout 20s)"),
			ContainSubstring("you do not need to repeat checks that already passed")))
		var seen api.Ticket
		Expect(json.Unmarshal([]byte(agentCommand(worker, "ticket", "show", id, "-o", "json")), &seen)).To(Succeed())
		Expect(seen.StageVerification).NotTo(BeNil())
		Expect(*seen.StageVerification.Checks).To(HaveLen(1))
		Expect((*seen.StageVerification.Checks)[0].Name).To(Equal("tests"))
		code, output := asAgent(worker, "project", "show", "runtime")
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("403"))
		code, output = run("ticket", "transition", id, "-o", "json")
		Expect(code).NotTo(Equal(0))
		var failure api.VerificationError
		Expect(json.NewDecoder(strings.NewReader(output)).Decode(&failure)).To(Succeed())
		Expect(failure.Verification.Status).To(Equal("failed"))
		Expect(*failure.Verification.Checks).To(HaveLen(1))
		Expect((*failure.Verification.Checks)[0].ExitCode).To(HaveValue(Equal(int64(1))))
		Expect(getTicket(id).Stage).To(HaveValue(Equal("implement")))
		Expect(agentCommand(worker, "ticket", "show", id)).To(And(
			ContainSubstring("Checks: tests failed (exit 1)"),
			ContainSubstring("agency ticket verification list "+id)))
		timedWorkflow := strings.Replace(workflow, "run: 'test -f check-pass', timeout: 20s", "run: 'sleep 30', timeout: 1s", 1)
		Expect(copyData([]byte(timedWorkflow), "/test/runtime.yaml", 0644)).To(Succeed())
		command("apply", "-f", "/test/runtime.yaml")
		code, output = run("ticket", "transition", id, "-o", "json")
		Expect(code).NotTo(Equal(0))
		Expect(json.NewDecoder(strings.NewReader(output)).Decode(&failure)).To(Succeed())
		Expect((*failure.Verification.Checks)[0].Status).To(Equal("timed_out"))
		Expect(getTicket(id).Stage).To(HaveValue(Equal("implement")))
		Expect(agentCommand(worker, "ticket", "show", id)).To(ContainSubstring("Checks: tests timed_out (1s)"))
		// The worker reads its history while it still owns the ticket: once the
		// ticket moves to testing, the handoff to the tester releases its session.
		history := verificationHistory(worker, id)
		Expect(history).To(HaveLen(2))
		Expect((*history[0].Checks)[0].Status).To(Equal("failed"))
		Expect((*history[1].Checks)[0].Status).To(Equal("timed_out"))
		Expect(agentCommand(worker, "ticket", "verification", "list", id)).To(MatchRegexp(
			`(?s)Attempt 1 · implement → testing · failed.*tests: \*\*failed\*\* · exit 1 · .* · ` + "`test -f check-pass`" + `.*Attempt 2 · implement → testing · failed.*tests: \*\*timed_out\*\*`))
		Expect(copyData([]byte(workflow), "/test/runtime.yaml", 0644)).To(Succeed())
		command("apply", "-f", "/test/runtime.yaml")
		workspace := getTicket(id).Agent.WorkspaceId
		Expect(workspace).NotTo(BeNil())
		var cwd string
		for _, w := range activeWorkspaces(false) {
			if w.ID == *workspace {
				cwd = w.Cwd
			}
		}
		Expect(cwd).NotTo(BeEmpty())
		runtimeCommand("touch", cwd+"/check-pass")
		command("ticket", "transition", id)
		Expect(getTicket(id).Stage).To(HaveValue(Equal("testing")))
		// Every attempt stays readable after the ticket moves on: failed, timed out, then passed.
		Expect(json.Unmarshal([]byte(command("ticket", "verification", "list", id, "-o", "json")), &history)).To(Succeed())
		Expect(history).To(HaveLen(3))
		Expect((*history[0].Checks)[0].Status).To(Equal("failed"))
		Expect((*history[1].Checks)[0].Status).To(Equal("timed_out"))
		Expect((*history[2].Checks)[0].Status).To(Equal("passed"))
		for _, attempt := range history {
			Expect(attempt.From).To(Equal("implement"))
			Expect(attempt.To).To(Equal("testing"))
		}
		Expect(command("ticket", "verification", "list", id)).To(MatchRegexp(
			`(?s)Attempt 1 · implement → testing · failed.*Attempt 2 · implement → testing · failed.*tests: \*\*timed_out\*\*.*Attempt 3 · implement → testing · passed.*tests: \*\*passed\*\* · exit 0`))
		// A worker of another ticket reads neither the ticket nor its history.
		var other api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "create", "--project", "runtime", "--workflow", "feature", "--title", "Someone else", "-o", "json")), &other)).To(Succeed())
		otherID := strconv.FormatInt(other.Id, 10)
		var otherReceipt api.LaunchDispatchReceipt
		Expect(json.Unmarshal([]byte(command("ticket", "dispatch", otherID, "-o", "json")), &otherReceipt)).To(Succeed())
		stranger := agentEnv(otherID, "developer", otherReceipt.DispatchId)
		for _, args := range [][]string{{"ticket", "verification", "list", id}, {"ticket", "show", id}} {
			code, output := asAgent(stranger, args...)
			Expect(code).NotTo(Equal(0), output)
			Expect(output).To(ContainSubstring("403"))
		}
		Eventually(func() bool { t := getTicket(id); return t.Handoff != nil && t.Handoff.Status == "sent" }, 60*time.Second, 200*time.Millisecond).Should(BeTrue())
	})
	It("records the end of a failed check's long output", func() {
		fixture, err := os.ReadFile("testdata/runtime.yaml")
		Expect(err).NotTo(HaveOccurred())
		base := strings.ReplaceAll(string(fixture), "PROJECT_KEY", projectKey)
		withCheck := func(lines int) string {
			return strings.Replace(base, "          prompt: Implement the change.\n", fmt.Sprintf("          prompt: Implement the change.\n          verification:\n            execution: worker-workspace\n            checks:\n              - name: tests\n                kind: command\n                command: {run: 'seq 1 %d; echo REAL-ERROR >&2; exit 1', timeout: 1m}\n", lines), 1)
		}
		Expect(copyData([]byte(withCheck(9000)), "/test/runtime.yaml", 0644)).To(Succeed())
		command("apply", "-f", "/test/runtime.yaml")
		var ticket api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "create", "--project", "runtime", "--workflow", "feature", "--title", "Long check output", "-o", "json")), &ticket)).To(Succeed())
		id := strconv.FormatInt(ticket.Id, 10)
		var receipt api.LaunchDispatchReceipt
		Expect(json.Unmarshal([]byte(command("ticket", "dispatch", id, "-o", "json")), &receipt)).To(Succeed())
		worker := agentEnv(id, "developer", receipt.DispatchId)
		command("ticket", "transition", id)
		// About 44 KB that the Paseo terminal keeps whole, then 20000 lines
		// whose start leaves its scrollback: both keep the error at the end.
		// Other counts kept lines that are not check output, such as the
		// terminal's echo of Agency's input.
		type recorded struct {
			Lines, Other int
			Status, End  string
			Truncated    bool
		}
		outputLine := regexp.MustCompile(`^([0-9]+|REAL-ERROR)$`)
		var got, want []recorded
		for i, lines := range []int{9000, 20000} {
			Expect(copyData([]byte(withCheck(lines)), "/test/runtime.yaml", 0644)).To(Succeed())
			command("apply", "-f", "/test/runtime.yaml")
			code, output := run("ticket", "transition", id, "-o", "json")
			Expect(code).NotTo(Equal(0))
			var failure api.VerificationError
			Expect(json.NewDecoder(strings.NewReader(output)).Decode(&failure)).To(Succeed())
			history := verificationHistory(worker, id)
			Expect(history).To(HaveLen(i + 1))
			// The transition response and the stored history agree.
			for _, checks := range []*[]api.CheckResult{failure.Verification.Checks, history[i].Checks} {
				Expect(*checks).To(HaveLen(1))
				check := (*checks)[0]
				wantEnd, end := fmt.Sprintf("%d\nREAL-ERROR", lines), strings.TrimRight(check.Stdout, "\n")
				other := 0
				for _, line := range strings.Split(end, "\n") {
					if !outputLine.MatchString(line) {
						other++
					}
				}
				got = append(got, recorded{Lines: lines, Other: other, Status: check.Status, End: end[max(0, len(end)-len(wantEnd)):], Truncated: check.StdoutTruncated != nil && *check.StdoutTruncated})
				want = append(want, recorded{Lines: lines, Status: "failed", End: wantEnd, Truncated: true})
				Expect(len(check.Stdout)).To(BeNumerically("<=", 32<<10))
			}
		}
		Expect(got).To(Equal(want))
		Expect(agentCommand(worker, "ticket", "verification", "list", id)).To(MatchRegexp(`(?s)Attempt 2 · .*\n20000\nREAL-ERROR\n`))
	})
	It("runs a review loop to approval, enforces its rules and then advances the stage", func() {
		rt := setupReview(3)
		id := rt.id
		// Only committed work is reviewed: Agency checks Git itself.
		runtimeCommand("sh", "-c", `cd "$0" && echo draft > design.md`, rt.dir)
		failure := requestTransition(rt.developer, id)
		Expect(failure.Verification.Status).To(Equal("failed"))
		Expect(failure.Verification.Error).To(HaveValue(ContainSubstring("uncommitted changes")))
		first := commitWork(rt, "design.md", "# Design")
		failure = requestTransition(rt.developer, id)
		Expect(failure.Verification.Status).To(Equal("waiting_for_review"))
		Expect(failure.Verification.Review).NotTo(BeNil())
		Expect(failure.Verification.Review.Round).To(Equal(1))
		Expect(failure.Verification.Review.HeadCommit).To(Equal(first))
		turn := waitForTurn(id, "reviewer", "review_request")
		Expect(turn.Review).NotTo(BeNil())
		Expect(turn.Review.Status).To(Equal(api.ReviewSummaryStatusReviewing))
		Expect(turn.Review.MaxRounds).To(Equal(3))
		Expect(turn.Status).To(Equal(api.TicketStatusWorking))
		Expect(turn.StatusReason).To(HaveValue(ContainSubstring("Review design-review round 1/3: the reviewer agent is reviewing")))
		reviewer := agentEnv(id, "reviewer", turn.Handoff.Id)

		// Roles are enforced by Agency, not by the agents' good manners.
		code, output := asAgent(reviewer, "ticket", "transition", id)
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("409"))
		code, output = asAgent(rt.developer, "ticket", "review", "finding", "add", id, "--severity", "blocking", "--title", "Not mine", "-m", "x")
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("403"))
		code, output = run("ticket", "review", "finding", "add", id, "--severity", "blocking", "--title", "Admins do not review", "-m", "x")
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("403"))
		code, output = run("ticket", "review", "decide", id, "F1", "--dismiss")
		Expect(code).NotTo(Equal(0), output)
		round := showReview(reviewer, id)
		Expect(round.DiffRange).To(HaveValue(HaveSuffix(".." + first)))
		Expect(agentCommand(reviewer, "ticket", "review", "show", id)).To(ContainSubstring("git diff " + *round.DiffRange))
		Expect(agentCommand(reviewer, "ticket", "show", id)).To(ContainSubstring("REVIEW-INSTRUCTIONS"))

		addFinding(reviewer, id, "blocking", "design.md", "Missing error model")
		addFinding(reviewer, id, "suggestion", "", "Add a diagram")
		// The reviewer must not change the shared worktree.
		runtimeCommand("sh", "-c", `cd "$0" && echo scribble > scribble.txt`, rt.dir)
		code, output = asAgent(reviewer, "ticket", "review", "submit", id)
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("uncommitted changes"))
		runtimeCommand("rm", rt.dir+"/scribble.txt")
		var submitted api.Review
		Expect(json.Unmarshal([]byte(agentCommand(reviewer, "ticket", "review", "submit", id, "-m", "One blocker", "-o", "json")), &submitted)).To(Succeed())
		Expect(submitted.Status).To(Equal(api.ReviewStatusChangesRequested))
		Expect(submitted.OpenBlockingFindings).To(Equal(1))
		waitForTurn(id, "developer", "review_response")

		// The stage agent has to answer the finding and commit a fix.
		failure = requestTransition(rt.developer, id)
		Expect(failure.Verification.Status).To(Equal("failed"))
		Expect(failure.Verification.Error).To(HaveValue(ContainSubstring("F1 still need a reply")))
		agentCommand(rt.developer, "ticket", "review", "reply", id, "F1", "--fixed", "-m", "Added the error model")
		// The suggestion never blocked approval, but it needs a decision too.
		failure = requestTransition(rt.developer, id)
		Expect(failure.Verification.Error).To(HaveValue(ContainSubstring("Suggestions F2 need your decision")))
		agentCommand(rt.developer, "ticket", "review", "reply", id, "F2", "--declined", "-m", "A diagram adds nothing here")
		code, output = asAgent(rt.developer, "ticket", "transition", id, "-o", "json")
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("HEAD is still the reviewed commit"))
		second := commitWork(rt, "design.md", "## Errors")
		failure = requestTransition(rt.developer, id)
		Expect(failure.Verification.Status).To(Equal("waiting_for_review"))
		Expect(failure.Verification.Review.Round).To(Equal(2))
		waitForTurn(id, "reviewer", "review_request")
		round = showReview(reviewer, id)
		Expect(round.DiffRange).To(HaveValue(Equal(first + ".." + second)))
		// Later rounds only accept findings on files that changed in the round.
		code, output = asAgent(reviewer, "ticket", "review", "finding", "add", id, "--severity", "blocking", "--file", "README.md", "--title", "Out of scope", "-m", "x")
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("was not changed in round 2"))
		agentCommand(reviewer, "ticket", "review", "reply", id, "F1", "--resolve")
		Expect(json.Unmarshal([]byte(agentCommand(reviewer, "ticket", "review", "submit", id, "-o", "json")), &submitted)).To(Succeed())
		Expect(submitted.Status).To(Equal(api.ReviewStatusApproved))
		Expect(submitted.ApprovedCommit).To(HaveValue(Equal(second)))
		woken := waitForTurn(id, "developer", "review_result")
		Expect(woken.Review.Status).To(Equal(api.ReviewSummaryStatusApproved))

		// The approved head advances without repeating the command checks.
		before := checkRuns(rt)
		Expect(before).To(BeNumerically(">=", 2))
		advanced := agentCommand(rt.developer, "ticket", "transition", id, "-o", "json")
		Expect(advanced).To(ContainSubstring(`"stage":"implement"`))
		Expect(checkRuns(rt)).To(Equal(before))
		history := reviewHistory(id)
		Expect(history).To(HaveLen(1))
		Expect(history[0].Status).To(Equal(api.ReviewStatusApproved))
		Expect(history[0].Rounds).To(HaveLen(2))
		Expect(history[0].Findings).To(HaveLen(2))
		Expect(history[0].Findings[0].Status).To(Equal(api.FindingStatusResolved))
		Expect(history[0].Findings[0].Comments).NotTo(BeEmpty())
		// The final attempt names the round-2 attempt that ran the checks.
		attempts := verificationHistory(rt.developer, id)
		from := reusedFrom(attempts)
		var ranChecks []api.VerificationResult
		for _, a := range attempts {
			if a.Status == "waiting_for_review" && a.Checks != nil && len(*a.Checks) > 0 {
				ranChecks = append(ranChecks, a)
			}
		}
		Expect(ranChecks).To(HaveLen(2))
		Expect(ranChecks[1].Commit).To(HaveValue(Equal(second)))
		Expect(from).To(Equal(ranChecks[1].Id))
		Expect(from).NotTo(Equal(ranChecks[0].Id))
		Expect(agentCommand(rt.developer, "ticket", "show", id)).To(ContainSubstring("not rerun; count passed in attempt " + from))
	})
	It("records which attempt's checks a round-1 approval reused", func() {
		rt := setupReview(3)
		id := rt.id
		commitWork(rt, "design.md", "# Design")
		Expect(requestTransition(rt.developer, id).Verification.Status).To(Equal("waiting_for_review"))
		reviewer := agentEnv(id, "reviewer", waitForTurn(id, "reviewer", "review_request").Handoff.Id)
		var approved api.Review
		Expect(json.Unmarshal([]byte(agentCommand(reviewer, "ticket", "review", "submit", id, "-m", "Looks good", "-o", "json")), &approved)).To(Succeed())
		Expect(approved.Status).To(Equal(api.ReviewStatusApproved))
		waitForTurn(id, "developer", "review_result")
		Expect(agentCommand(rt.developer, "ticket", "transition", id, "-o", "json")).To(ContainSubstring(`"stage":"implement"`))
		Expect(checkRuns(rt)).To(Equal(1))
		attempts := verificationHistory(rt.developer, id)
		Expect(attempts).To(HaveLen(2))
		from := reusedFrom(attempts)
		Expect(from).To(Equal(attempts[0].Id))
		Expect(attempts[0].Checks).NotTo(BeNil())
		Expect(*attempts[0].Checks).To(HaveLen(1))
		Expect(agentCommand(rt.developer, "ticket", "show", id)).To(ContainSubstring("not rerun; count passed in attempt " + attempts[0].Id))
	})
	It("requires a decision on every suggestion of an approved review", func() {
		rt := setupReview(3)
		id := rt.id
		commitWork(rt, "design.md", "# Design")
		requestTransition(rt.developer, id)
		reviewer := agentEnv(id, "reviewer", waitForTurn(id, "reviewer", "review_request").Handoff.Id)
		addFinding(reviewer, id, "suggestion", "", "Add a diagram")
		addFinding(reviewer, id, "suggestion", "", "Name the limit")
		var submitted api.Review
		Expect(json.Unmarshal([]byte(agentCommand(reviewer, "ticket", "review", "submit", id, "-o", "json")), &submitted)).To(Succeed())
		Expect(submitted.Status).To(Equal(api.ReviewStatusApproved))
		Expect(submitted.UndecidedSuggestions).To(Equal(2))
		woken := waitForTurn(id, "developer", "review_result")
		Expect(woken.Review.UndecidedSuggestions).To(Equal(2))

		// The transition lists what needs a decision and runs no checks.
		before := checkRuns(rt)
		failure := requestTransition(rt.developer, id)
		Expect(failure.Verification.Status).To(Equal("failed"))
		Expect(failure.Verification.Error).To(HaveValue(And(ContainSubstring("Suggestions F1, F2 need your decision"), ContainSubstring("agency ticket review reply "+id+" F2 --declined -m REASON"))))
		Expect(checkRuns(rt)).To(Equal(before))
		Expect(agentCommand(rt.developer, "ticket", "review", "show", id)).To(ContainSubstring("Suggestions: 2 (0 applied, 0 declined, 2 undecided)"))

		// Only the stage agent decides, with a reason when it declines.
		code, output := asAgent(reviewer, "ticket", "review", "reply", id, "F1", "--declined", "-m", "no")
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("403"))
		code, output = asAgent(rt.developer, "ticket", "review", "reply", id, "F1", "--declined")
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("needs a reason"))
		code, output = asAgent(rt.developer, "ticket", "review", "reply", id, "F1", "--fixed")
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("is a suggestion"))
		agentCommand(rt.developer, "ticket", "review", "reply", id, "F1", "--declined", "-m", "Out of scope")

		// Applied needs a commit; the answer can still be changed to declined.
		agentCommand(rt.developer, "ticket", "review", "reply", id, "F2", "--applied")
		failure = requestTransition(rt.developer, id)
		Expect(failure.Verification.Error).To(HaveValue(ContainSubstring("F2 was answered as applied, but HEAD is still the approved commit")))
		agentCommand(rt.developer, "ticket", "review", "reply", id, "F2", "--declined", "-m", "Already covered by the Limits section")
		review := showReview(rt.developer, id)
		Expect(review.Status).To(Equal(api.ReviewStatusApproved))
		Expect(review.DeclinedSuggestions).To(Equal(2))
		Expect(review.UndecidedSuggestions).To(Equal(0))
		Expect(agentCommand(rt.developer, "ticket", "review", "show", id)).To(ContainSubstring("Decision: declined in round 1: Out of scope"))

		// Nothing was committed: the stage advances without another round or checks.
		advanced := agentCommand(rt.developer, "ticket", "transition", id, "-o", "json")
		Expect(advanced).To(ContainSubstring(`"stage":"implement"`))
		Expect(checkRuns(rt)).To(Equal(before))
		history := reviewHistory(id)
		Expect(history).To(HaveLen(1))
		Expect(history[0].Rounds).To(HaveLen(1))
		Expect(history[0].DeclinedSuggestions).To(Equal(2))
	})
	It("opens another round when a suggestion is applied after approval", func() {
		rt := setupReview(3)
		id := rt.id
		commitWork(rt, "design.md", "# Design")
		requestTransition(rt.developer, id)
		reviewer := agentEnv(id, "reviewer", waitForTurn(id, "reviewer", "review_request").Handoff.Id)
		addFinding(reviewer, id, "suggestion", "", "Add a diagram")
		addFinding(reviewer, id, "suggestion", "", "Name the limit")
		agentCommand(reviewer, "ticket", "review", "submit", id, "-o", "json")
		waitForTurn(id, "developer", "review_result")
		agentCommand(rt.developer, "ticket", "review", "reply", id, "F1", "--declined", "-m", "Out of scope")
		commitWork(rt, "design.md", "## Limits")
		agentCommand(rt.developer, "ticket", "review", "reply", id, "F2", "--applied", "-m", "Added the Limits section")
		failure := requestTransition(rt.developer, id)
		Expect(failure.Verification.Status).To(Equal("waiting_for_review"))
		Expect(failure.Verification.Review.Round).To(Equal(2))
		second := strings.TrimSpace(runtimeCommand("sh", "-c", `cd "$0" && git rev-parse HEAD`, rt.dir))
		waitForTurn(id, "reviewer", "review_request")
		round := showReview(reviewer, id)
		Expect(round.Round).To(Equal(2))
		Expect(round.Findings[1].Status).To(Equal(api.FindingStatusApplied))
		comments := round.Findings[1].Comments
		Expect(comments[len(comments)-1].Commit).To(HaveValue(Equal(second)))
		// While the reviewer's round runs, the stage agent cannot change a decision.
		code, output := asAgent(rt.developer, "ticket", "review", "reply", id, "F1", "--applied")
		Expect(code).NotTo(Equal(0))
		Expect(output).To(MatchRegexp("403|409"))
		agentCommand(reviewer, "ticket", "review", "submit", id, "-o", "json")
		waitForTurn(id, "developer", "review_result")
		Expect(agentCommand(rt.developer, "ticket", "transition", id, "-o", "json")).To(ContainSubstring(`"stage":"implement"`))
	})
	It("escalates unresolved findings to an admin who upholds one and dismisses the other", func() {
		rt := setupReview(1)
		id := rt.id
		commitWork(rt, "design.md", "# Design")
		requestTransition(rt.developer, id)
		reviewer := agentEnv(id, "reviewer", waitForTurn(id, "reviewer", "review_request").Handoff.Id)
		addFinding(reviewer, id, "blocking", "design.md", "No rollback plan")
		addFinding(reviewer, id, "blocking", "design.md", "No metrics")
		var escalated api.Review
		Expect(json.Unmarshal([]byte(agentCommand(reviewer, "ticket", "review", "submit", id, "-o", "json")), &escalated)).To(Succeed())
		Expect(escalated.Status).To(Equal(api.ReviewStatusEscalated))
		Expect(escalated.Turn).To(HaveValue(Equal(api.ReviewTurnAdmin)))
		current := getTicket(id)
		Expect(current.Status).To(Equal(api.TicketStatusAwaitingGate))
		Expect(current.StatusReason).To(HaveValue(ContainSubstring("Review design-review escalated: 2 findings need a decision")))
		// The loop waits for the admin: asking again changes nothing.
		failure := requestTransition("AGENCY_TOKEN="+os.Getenv("AGENCY_INTEGRATION_TOKEN"), id)
		Expect(failure.Verification.Status).To(Equal("waiting_for_review"))
		code, _ := asAgent(reviewer, "ticket", "review", "decide", id, "F1", "--uphold")
		Expect(code).NotTo(Equal(0))
		decided := command("ticket", "review", "decide", id, "F1", "--uphold", "-m", "A rollback plan is required", "-o", "json")
		Expect(decided).To(ContainSubstring(`"status":"escalated"`))
		var granted api.Review
		Expect(json.Unmarshal([]byte(command("ticket", "review", "decide", id, "F2", "--dismiss", "-o", "json")), &granted)).To(Succeed())
		Expect(granted.Status).To(Equal(api.ReviewStatusChangesRequested))
		Expect(granted.MaxRounds).To(Equal(2))
		waitForTurn(id, "developer", "review_response")
		code, output := asAgent(rt.developer, "ticket", "review", "reply", id, "F1", "--dispute", "-m", "no")
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("cannot be disputed"))
		agentCommand(rt.developer, "ticket", "review", "reply", id, "F1", "--fixed", "-m", "Added a rollback plan")
		commitWork(rt, "design.md", "## Rollback")
		failure = requestTransition(rt.developer, id)
		Expect(failure.Verification.Review.Round).To(Equal(2))
		waitForTurn(id, "reviewer", "review_request")
		agentCommand(reviewer, "ticket", "review", "reply", id, "F1", "--resolve")
		Expect(json.Unmarshal([]byte(agentCommand(reviewer, "ticket", "review", "submit", id, "-o", "json")), &escalated)).To(Succeed())
		Expect(escalated.Status).To(Equal(api.ReviewStatusApproved))
		waitForTurn(id, "developer", "review_result")
		Expect(agentCommand(rt.developer, "ticket", "transition", id, "-o", "json")).To(ContainSubstring(`"stage":"implement"`))
		history := reviewHistory(id)
		Expect(history).To(HaveLen(1))
		Expect(history[0].Rounds[1].GrantedBy).To(HaveValue(HavePrefix("admin/")))
		Expect(history[0].Findings[1].Status).To(Equal(api.FindingStatusDismissed))
	})
	It("lets an admin dismiss every escalated finding and wakes the stage agent", func() {
		rt := setupReview(1)
		id := rt.id
		commitWork(rt, "design.md", "# Design")
		requestTransition(rt.developer, id)
		reviewer := agentEnv(id, "reviewer", waitForTurn(id, "reviewer", "review_request").Handoff.Id)
		addFinding(reviewer, id, "blocking", "", "Too vague")
		addFinding(reviewer, id, "blocking", "", "Too long")
		agentCommand(reviewer, "ticket", "review", "submit", id)
		var approved api.Review
		Expect(json.Unmarshal([]byte(command("ticket", "review", "decide", id, "--all", "--dismiss", "-m", "Good enough", "-o", "json")), &approved)).To(Succeed())
		Expect(approved.Status).To(Equal(api.ReviewStatusApproved))
		Expect(approved.OpenBlockingFindings).To(Equal(0))
		waitForTurn(id, "developer", "review_result")
		Expect(agentCommand(rt.developer, "ticket", "transition", id, "-o", "json")).To(ContainSubstring(`"stage":"implement"`))
	})
	// The pull request specs act as the stage agent: the real CLI runs in the
	// worker container, Git pushes go to a bare repository standing in for
	// origin, and the fake gh on the Agency server answers Agency's GitHub reads from a
	// state file the spec edits (the agent's own gh work is simulated there too).
	type prTicket struct {
		reviewTicket
		repoName, branch, origin string
		gh                       *fakeGitHub
	}
	// setupPRFor applies the pull request workflow. tail replaces the stage after
	// the pull request stage and retro adds a spec.retro block ("" for none).
	var setupPRFor func(maxRounds int, tail, retro string) *prTicket
	// prOptions adjust the pull request workflow: the pullRequest block's extra
	// fields and the verification of the stage before it.
	prOptions := struct{ pullRequest, implement string }{}
	setupPR := func(maxRounds int) *prTicket {
		return setupPRFor(maxRounds, `        - name: testing
          agent: tester
          prompt: DESTINATION-TESTER-PROMPT inspect the merged change.
`, "")
	}
	setupPRFor = func(maxRounds int, tail, retro string) *prTicket {
		suffix := strings.TrimPrefix(runtimeName, "runtime-")
		repoName := "pr-" + suffix
		workflow := fmt.Sprintf(`apiVersion: agency/v1
kind: Project
metadata:
  project: runtime
spec:
  repository: github.com/example/%s
  agentRuntime: {type: paseo, paseo: {projectKey: %s}}
%s  agents:
    - name: developer
      provider: {kind: mock, mock: {model: e2e-fast-stream, mode: load-test}}
      prompt: Developer standing instructions.
    - name: tester
      provider: {kind: mock, mock: {model: e2e-fast-stream, mode: load-test}}
      prompt: Independent tester standing instructions.
  workflows:
    feature:
      stages:
        - name: implement
          agent: developer
          prompt: Implement the change.
%s        - name: pull-request
          agent: developer
          prompt: PR-STAGE-PROMPT open the pull request.
          pullRequest: {maxRounds: %d%s}
%s`, repoName, projectKey, retro, prOptions.implement, maxRounds, prOptions.pullRequest, tail)
		Expect(copyData([]byte(workflow), "/test/runtime.yaml", 0644)).To(Succeed())
		command("apply", "-f", "/test/runtime.yaml")
		var ticket api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "create", "--project", "runtime", "--workflow", "feature", "--title", "Babysat change", "-o", "json")), &ticket)).To(Succeed())
		id := strconv.FormatInt(ticket.Id, 10)
		var receipt api.LaunchDispatchReceipt
		Expect(json.Unmarshal([]byte(command("ticket", "dispatch", id, "-o", "json")), &receipt)).To(Succeed())
		origin := testDir + "/origin.git"
		runtimeCommand("git", "init", "-q", "--bare", origin)
		runtimeCommand("git", "-C", receipt.Workspace.Directory, "remote", "add", "origin", origin)
		pt := &prTicket{reviewTicket: reviewTicket{id: id, dir: receipt.Workspace.Directory, dispatch: receipt.DispatchId, developer: agentEnv(id, "developer", receipt.DispatchId)},
			repoName: repoName, origin: origin, branch: strings.TrimSpace(runtimeCommand("git", "-C", receipt.Workspace.Directory, "rev-parse", "--abbrev-ref", "HEAD"))}
		pt.gh = &fakeGitHub{ctx: ctx, agency: agencyContainer, owner: "example", name: repoName, prs: map[int]*ghPR{}}
		code, output, err := execInContainer(ctx, agencyContainer, "mkdir", "-p", "/tmp/fake-gh")
		Expect(err).NotTo(HaveOccurred())
		Expect(code).To(Equal(0), output)
		pt.gh.publish()
		agentCommand(pt.developer, "ticket", "transition", id)
		Expect(getTicket(id).Stage).To(HaveValue(Equal("pull-request")))
		return pt
	}
	gitIn := func(dir string, args ...string) string {
		return strings.TrimSpace(runtimeCommand(append([]string{"git", "-C", dir, "-c", "user.name=Agency-Test", "-c", "user.email=agency-test@example.invalid"}, args...)...))
	}
	// pushWork commits in the ticket worktree and pushes the branch to origin.
	pushWork := func(pt *prTicket, file, text string) string {
		head := commitWork(pt.reviewTicket, file, text)
		gitIn(pt.dir, "push", "-q", "origin", "HEAD:refs/heads/"+pt.branch)
		return head
	}
	// prState explains a pull request spec's timeout: the ticket as the API
	// returns it, and the whole trace of what Agency did for it.
	prState := func(id string) string {
		_, ticket := run("ticket", "show", id, "-o", "json")
		_, trace := run("ticket", "trace", id, "--all")
		return "TICKET:\n" + ticket + "\nTRACE:\n" + trace
	}
	waitForRound := func(id string, round int) api.Ticket {
		var current api.Ticket
		Eventually(func() bool {
			current = getTicket(id)
			return current.PullRequest != nil && current.PullRequest.Round == round && current.PullRequest.RoundOpen && current.Handoff != nil &&
				current.Handoff.Status == "sent" && current.Handoff.Purpose != nil && *current.Handoff.Purpose == "pull_request"
		}, 120*time.Second, 200*time.Millisecond).Should(BeTrue(), func() string { return fmt.Sprintf("round %d did not open\n%s", round, prState(id)) })
		return current
	}
	eventuallyTicket := func(id, what string, check func(api.Ticket) bool) api.Ticket {
		var current api.Ticket
		Eventually(func() bool {
			current = getTicket(id)
			return check(current)
		}, 120*time.Second, 200*time.Millisecond).Should(BeTrue(), func() string { return what + "\n" + prState(id) })
		return current
	}
	agentLogs := func(ticket api.Ticket) string {
		return agentTimeline(ticket.Agent.AgentId)
	}
	alice := func(id, text string, at time.Time) ghComment {
		return ghComment{ID: id, Author: "alice", Body: text, Database: 5000 + len(id), At: at}
	}
	startWatch := func(pt *prTicket) *ghPR {
		head := pushWork(pt, "feature.txt", "first version")
		pr := pt.gh.open(7, pt.branch, head)
		failure := requestTransition(pt.developer, pt.id)
		Expect(failure.Verification.Status).To(Equal("waiting_for_pull_request"))
		Expect(failure.Verification.PullRequest).NotTo(BeNil())
		Expect(failure.Verification.PullRequest.Number).To(Equal(7))
		Expect(failure.Verification.PullRequest.AgentLogin).To(Equal("agency-bot"))
		return pr
	}
	It("reminds a developer that stopped in the pull-request stage without opening the PR, once", func() {
		pt := setupPR(5)
		id := pt.id
		// The same agent ran implement, so entering the stage sent no handoff.
		// Idle without a PR, the agent gets one round-0 wake-up.
		reminded := eventuallyTicket(id, "the reminder was sent", func(t api.Ticket) bool {
			return t.Handoff != nil && t.Handoff.Status == "sent" && t.Handoff.Purpose != nil && *t.Handoff.Purpose == "pull_request_open"
		})
		Expect(reminded.Handoff.Stage).To(Equal("pull-request"))
		Eventually(func() string { return agentLogs(reminded) }, 30*time.Second, 500*time.Millisecond).Should(And(ContainSubstring("no pull request has been opened yet"), ContainSubstring("gh pr create"), ContainSubstring("agency ticket transition "+id)))
		// Idle again, still without a PR: a real stop with a specific reason.
		stopped := eventuallyTicket(id, "awaiting input with the specific reason", func(t api.Ticket) bool {
			return t.Status == api.TicketStatusAwaitingInput && t.StatusReason != nil && strings.Contains(*t.StatusReason, "no PR has been opened yet")
		})
		Expect(*stopped.StatusReason).To(ContainSubstring("stopped after being reminded"))
		// Exactly one reminder per entry into the stage.
		sent := strings.Count(agentLogs(stopped), "no pull request has been opened yet")
		Expect(sent).To(BeNumerically(">=", 1))
		Consistently(func() bool {
			current := getTicket(id)
			return current.Handoff != nil && current.Handoff.Id == reminded.Handoff.Id && strings.Count(agentLogs(current), "no pull request has been opened yet") == sent
		}, quietWindow, 500*time.Millisecond).Should(BeTrue())
		// Opening the PR afterwards starts the watch normally.
		startWatch(pt)
		Expect(getTicket(id).PullRequest).NotTo(BeNil())
	})
	It("looks after a pull request through failed CI, a disputed review thread and approval until it is merged", func() {
		pt := setupPR(5)
		id := pt.id
		Expect(getTicket(id).Prompt).To(HaveValue(And(ContainSubstring("PR-STAGE-PROMPT"), ContainSubstring("gh pr create --base main"))))

		// Without a PR, Agency says what to do and starts nothing.
		failure := requestTransition(pt.developer, id)
		Expect(failure.Verification.Status).To(Equal("failed"))
		Expect(failure.Verification.Error).To(HaveValue(ContainSubstring("No open PR has head " + pt.branch + ". Push the branch and open it with gh pr create --base main")))
		runtimeCommand("sh", "-c", `cd "$0" && echo scratch > scratch.txt`, pt.dir)
		pr := pt.gh.open(7, pt.branch, strings.Repeat("0", 40))
		failure = requestTransition(pt.developer, id)
		Expect(failure.Verification.Error).To(HaveValue(ContainSubstring("uncommitted changes")))
		runtimeCommand("rm", pt.dir+"/scratch.txt")
		head := pushWork(pt, "feature.txt", "first version")
		failure = requestTransition(pt.developer, id)
		Expect(failure.Verification.Error).To(HaveValue(ContainSubstring("Run git pull --no-rebase")))
		pr.Head = head
		pt.gh.publish()
		failure = requestTransition(pt.developer, id)
		Expect(failure.Verification.Status).To(Equal("waiting_for_pull_request"))
		Expect(failure.Verification.PullRequest.Round).To(Equal(0))
		watching := getTicket(id)
		Expect(watching.Stage).To(HaveValue(Equal("pull-request")))
		Expect(watching.NextAction).To(HaveValue(Equal(api.Yield)))
		Expect(watching.PullRequest).NotTo(BeNil())
		Expect(watching.PullRequest.Status).To(Equal(api.PullRequestSummaryStatusWatching))
		Expect(agentCommand(pt.developer, "ticket", "show", id)).To(ContainSubstring("No round is open"))

		// CI fails on the PR's head: Agency wakes the agent with the failed check.
		pr.Checks = []ghCheck{{Name: "unit", Status: "COMPLETED", Conclusion: "FAILURE", Run: 101}}
		pt.gh.publish()
		turn := waitForRound(id, 1)
		Expect(turn.PullRequest.Items).To(HaveLen(1))
		Expect(turn.PullRequest.Items[0].Label).To(Equal("K1"))
		Eventually(func() string { return agentLogs(turn) }, 30*time.Second, 500*time.Millisecond).Should(And(ContainSubstring("round 1 of 5"), ContainSubstring("K1 unit failure"), ContainSubstring("workflow run 101")))
		Expect(agentCommand(pt.developer, "ticket", "show", id)).To(ContainSubstring("K1 [check] **open**"))
		failure = requestTransition(pt.developer, id)
		Expect(failure.Verification.Status).To(Equal("failed"))
		Expect(failure.Verification.Error).To(HaveValue(ContainSubstring("K1 (unit) still fails on the same commit")))
		head = pushWork(pt, "feature.txt", "fix the failing test")
		pr.Head, pr.Checks = head, []ghCheck{{Name: "unit", Status: "IN_PROGRESS", Run: 102}}
		pt.gh.publish()
		failure = requestTransition(pt.developer, id)
		Expect(failure.Verification.Status).To(Equal("waiting_for_pull_request"))
		Expect(failure.Verification.Error).To(HaveValue(ContainSubstring("Round 1 of PR #7 is complete")))
		waiting := eventuallyTicket(id, "waiting for CI", func(t api.Ticket) bool {
			return t.Status == api.TicketStatusAwaitingExternal && t.StatusReason != nil && strings.Contains(*t.StatusReason, "waiting for CI")
		})
		Expect(waiting.PullRequest.RoundOpen).To(BeFalse())

		// A reviewer opens a thread; the agent disputes it without changing code.
		now := time.Now()
		pr.Checks = []ghCheck{{Name: "unit", Status: "COMPLETED", Conclusion: "SUCCESS", Run: 102}}
		pr.Threads = []ghThread{{ID: "TH1", Comments: []ghComment{alice("c1", "Please rename the feature file", now.Add(-time.Minute))}}}
		pt.gh.publish()
		turn = waitForRound(id, 2)
		Expect(turn.PullRequest.Items).To(HaveLen(1))
		Expect(turn.PullRequest.Items[0].Label).To(Equal("T1"))
		Eventually(func() string { return agentLogs(turn) }, 30*time.Second, 500*time.Millisecond).Should(And(ContainSubstring("round 2 of 5"), ContainSubstring("T1 alice on feature.txt:1"), ContainSubstring("Please rename the feature file")))
		failure = requestTransition(pt.developer, id)
		Expect(failure.Verification.Error).To(HaveValue(And(ContainSubstring("T1"), ContainSubstring("has no reply from agency-bot"))))
		pr.Threads[0].Comments = append(pr.Threads[0].Comments, ghComment{ID: "c2", Author: "agency-bot", Body: "I am not renaming it: the name is public API.", Database: 5002, At: now.Add(time.Minute)})
		pt.gh.publish()
		failure = requestTransition(pt.developer, id)
		Expect(failure.Verification.Status).To(Equal("waiting_for_pull_request"))
		answered := eventuallyTicket(id, "waiting for alice", func(t api.Ticket) bool {
			return t.Status == api.TicketStatusAwaitingExternal && t.StatusReason != nil && strings.Contains(*t.StatusReason, "waiting for alice to answer T1")
		})
		Expect(answered.PullRequest.Round).To(Equal(2))

		// Alice accepts the dispute and approves: the PR is ready, and a human merges it.
		pr.Threads[0].Resolved, pr.Decision = true, "APPROVED"
		pt.gh.publish()
		ready := eventuallyTicket(id, "ready to merge", func(t api.Ticket) bool {
			return t.Status == api.TicketStatusAwaitingGate && t.StatusReason != nil && strings.Contains(*t.StatusReason, "PR #7 is ready to merge")
		})
		Expect(ready.PullRequest.Ready).To(BeTrue())
		// An admin cannot move a ticket on while its PR is open.
		code, output := run("ticket", "transition", id)
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("Merge or close it on GitHub first"))
		// The agent's request never moves the ticket either.
		failure = requestTransition(pt.developer, id)
		Expect(failure.Verification.Status).To(Equal("waiting_for_pull_request"))
		Expect(getTicket(id).Stage).To(HaveValue(Equal("pull-request")))
		pr.State, pr.Merged, pr.MergedBy, pr.MergeCommit = "MERGED", true, "alice", strings.Repeat("c", 40)
		pt.gh.publish()
		moved := eventuallyTicket(id, "moved to testing", func(t api.Ticket) bool {
			return t.Stage != nil && *t.Stage == "testing" && t.Handoff != nil && t.Handoff.Status == "sent" && t.Agent != nil && t.Agent.Name != nil && *t.Agent.Name == "tester"
		})
		Expect(moved.PullRequest.Status).To(Equal(api.PullRequestSummaryStatusMerged))
		Expect(moved.PullRequest.MergeCommit).To(HaveValue(Equal(strings.Repeat("c", 40))))
		Expect(moved.PullRequest.MergedBy).To(HaveValue(Equal("alice")))
		Expect(moved.Prompt).To(HaveValue(ContainSubstring("DESTINATION-TESTER-PROMPT")))
		Expect(moved.Verification).NotTo(BeNil())
		Expect(moved.Verification.Actor).To(HaveValue(Equal("agency/pull-request")))
		Expect(moved.Verification.Status).To(Equal("passed"))

		// Agency only reads GitHub, with its own token and without its secrets.
		calls := pt.gh.calls()
		Expect(len(calls)).To(BeNumerically(">", 3))
		for _, call := range calls {
			Expect(call.Mutation).To(BeFalse())
			Expect(call.Args).To(Equal([]string{"api", "graphql"}))
			Expect(call.Token).To(Equal("integration-token"))
			Expect(call.AgencyEnv).To(BeEmpty())
		}
	})
	// The up-to-date specs use a workflow that sets requireUpToDate. Its
	// implement stage has a fast check that fails while broken-by-main.txt exists.
	setupUpToDatePR := func(maxRounds int) *prTicket {
		prOptions.pullRequest = ", requireUpToDate: true"
		prOptions.implement = "          verification:\n            execution: worker-workspace\n            checks:\n              - name: no-breakage\n                kind: command\n                command: {run: 'test ! -f broken-by-main.txt', timeout: 1m}\n"
		DeferCleanup(func() { prOptions.pullRequest, prOptions.implement = "", "" })
		return setupPR(maxRounds)
	}
	// mainMoves lands a commit on main in the project repository and reports
	// the PR as that many commits behind, as GitHub's comparison does.
	mainMoves := func(pr *ghPR, file string, behindBy int) {
		runtimeCommand("sh", "-c", `cd "$0/project" && echo news > "$1" && git add -A && git -c user.name=Agency-Test -c user.email=agency-test@example.invalid commit -qm "main moves on"`, testDir, file)
		pr.BehindBy = behindBy
	}
	latestAttempt := func(id string) api.VerificationResult {
		var attempts []api.VerificationResult
		Expect(json.Unmarshal([]byte(command("ticket", "verification", "list", id, "-o", "json")), &attempts)).To(Succeed())
		Expect(attempts).NotTo(BeEmpty())
		return attempts[len(attempts)-1]
	}
	It("keeps a pull request up to date with its base without branch protection", func() {
		pt := setupUpToDatePR(6)
		id := pt.id
		Expect(getTicket(id).Prompt).To(HaveValue(ContainSubstring("requires the branch to contain the current base branch")))
		pr := startWatch(pt)
		pr.Decision = "APPROVED"
		pt.gh.publish()
		ready := eventuallyTicket(id, "ready to merge", func(t api.Ticket) bool {
			return t.Status == api.TicketStatusAwaitingGate && t.StatusReason != nil && strings.Contains(*t.StatusReason, "PR #7 is ready to merge")
		})
		Expect(ready.PullRequest.RequireUpToDate).To(HaveValue(BeTrue()))
		Expect(ready.PullRequest.BehindBy).To(HaveValue(Equal(0)))

		// Main moves on; GitHub still says CLEAN because nothing enforces the update.
		mainMoves(pr, "broken-by-main.txt", 1)
		pt.gh.publish()
		turn := waitForRound(id, 1)
		Expect(turn.PullRequest.Conditions).To(ConsistOf(api.PullRequestSummaryConditionsBehind))
		Expect(turn.PullRequest.Ready).To(BeFalse())
		Expect(turn.Status).NotTo(Equal(api.TicketStatusAwaitingGate))
		// The mock agent may already be idle past the grace by the time the
		// snapshot is read on a loaded host, which changes the reason; only
		// a ticket still working on the round must say what it is doing.
		if turn.Status == api.TicketStatusWorking {
			Expect(turn.StatusReason).To(HaveValue(ContainSubstring("updating the branch with main")))
		}
		for _, want := range []string{"it must contain main's latest commit", "Merge origin/main into your branch", "no-breakage (`test ! -f broken-by-main.txt`)"} {
			Eventually(func() string { return agentLogs(turn) }, 30*time.Second, 500*time.Millisecond).Should(ContainSubstring(want))
		}
		Expect(agentLogs(turn)).NotTo(ContainSubstring("branch protection requires"))
		Expect(agentCommand(pt.developer, "ticket", "show", id)).To(ContainSubstring("the branch is 1 commit behind"))

		// Submitting without a new commit fails.
		failure := requestTransition(pt.developer, id)
		Expect(failure.Verification.Error).To(HaveValue(ContainSubstring("needs a new commit")))
		// An unrelated commit does not contain main: no checks run.
		head := pushWork(pt, "feature.txt", "unrelated")
		pr.Head = head
		pt.gh.publish()
		failure = requestTransition(pt.developer, id)
		Expect(failure.Verification.Error).To(HaveValue(ContainSubstring("still 1 commit behind main")))
		Expect(latestAttempt(id).Checks).To(Or(BeNil(), HaveValue(BeEmpty())))
		// Merging main brings the breakage in: the check fails and the round stays open.
		gitIn(pt.dir, "merge", "-q", "--no-edit", "main")
		gitIn(pt.dir, "push", "-q", "origin", "HEAD:refs/heads/"+pt.branch)
		pr.Head, pr.BehindBy = gitIn(pt.dir, "rev-parse", "HEAD"), 0
		pt.gh.publish()
		failure = requestTransition(pt.developer, id)
		Expect(failure.Verification.Status).To(Equal("failed"))
		Expect(failure.Verification.Error).To(HaveValue(And(ContainSubstring("no-breakage"), ContainSubstring("after the merge of main"))))
		attempt := latestAttempt(id)
		Expect(attempt.Checks).To(HaveValue(HaveLen(1)))
		Expect((*attempt.Checks)[0].Status).To(Equal("failed"))
		Expect(getTicket(id).PullRequest.RoundOpen).To(BeTrue())
		// The agent fixes the breakage and the PR is ready again.
		runtimeCommand("rm", pt.dir+"/broken-by-main.txt")
		gitIn(pt.dir, "add", "-A")
		gitIn(pt.dir, "commit", "-qm", "adapt to main")
		gitIn(pt.dir, "push", "-q", "origin", "HEAD:refs/heads/"+pt.branch)
		pr.Head = gitIn(pt.dir, "rev-parse", "HEAD")
		pt.gh.publish()
		failure = requestTransition(pt.developer, id)
		Expect(failure.Verification.Status).To(Equal("waiting_for_pull_request"))
		attempt = latestAttempt(id)
		Expect(attempt.Checks).To(HaveValue(HaveLen(1)))
		Expect((*attempt.Checks)[0].Status).To(Equal("passed"))
		Expect(attempt.Commit).To(HaveValue(Equal(pr.Head)))
		eventuallyTicket(id, "ready again", func(t api.Ticket) bool {
			return t.Status == api.TicketStatusAwaitingGate && t.StatusReason != nil && strings.Contains(*t.StatusReason, "PR #7 is ready to merge")
		})
	})
	It("wakes the agent for a branch that is behind only once the PR is otherwise ready", func() {
		pt := setupUpToDatePR(6)
		id := pt.id
		pr := startWatch(pt)
		pr.Checks = []ghCheck{{Name: "unit", Status: "IN_PROGRESS", Run: 107}}
		pr.BehindBy = 2
		pt.gh.publish()
		eventuallyTicket(id, "waiting for CI", func(t api.Ticket) bool {
			return t.Status == api.TicketStatusAwaitingExternal && t.StatusReason != nil && strings.Contains(*t.StatusReason, "waiting for CI")
		})
		Consistently(func() int { return getTicket(id).PullRequest.Round }, quietWindow, 500*time.Millisecond).Should(Equal(0))
		pr.Checks = []ghCheck{{Name: "unit", Status: "COMPLETED", Conclusion: "SUCCESS", Run: 107}}
		pt.gh.publish()
		turn := waitForRound(id, 1)
		Expect(turn.PullRequest.Conditions).To(ConsistOf(api.PullRequestSummaryConditionsBehind))
	})
	It("wakes the agent once when GitHub also reports the branch as behind", func() {
		pt := setupUpToDatePR(6)
		id := pt.id
		pr := startWatch(pt)
		pr.MergeState, pr.BehindBy = "BEHIND", 2
		pt.gh.publish()
		turn := waitForRound(id, 1)
		Expect(turn.PullRequest.Conditions).To(ConsistOf(api.PullRequestSummaryConditionsBehind))
		Consistently(func() int { return getTicket(id).PullRequest.Round }, quietWindow, 500*time.Millisecond).Should(Equal(1))
	})
	It("does not report a pull request ready while GitHub has not compared its branch", func() {
		pt := setupUpToDatePR(6)
		id := pt.id
		pr := startWatch(pt)
		pr.Decision = "APPROVED"
		pt.gh.publish()
		eventuallyTicket(id, "ready to merge", func(t api.Ticket) bool { return t.PullRequest != nil && t.PullRequest.Ready })
		for _, mode := range []string{"none", "stale", "noBase"} {
			pr.Compare = mode
			pt.gh.publish()
			unknown := eventuallyTicket(id, "waiting for the comparison ("+mode+")", func(t api.Ticket) bool {
				return t.Status == api.TicketStatusAwaitingExternal && t.StatusReason != nil && strings.Contains(*t.StatusReason, "waiting for GitHub to compare the branch with main")
			})
			Expect(unknown.PullRequest.Ready).To(BeFalse())
			Expect(unknown.PullRequest.Conditions).To(BeEmpty())
			Consistently(func() int { return getTicket(id).PullRequest.Round }, quietWindow, 500*time.Millisecond).Should(Equal(0))
			pr.Compare = ""
			pt.gh.publish()
			eventuallyTicket(id, "ready again", func(t api.Ticket) bool { return t.PullRequest != nil && t.PullRequest.Ready })
		}
	})
	It("keeps today's behavior when requireUpToDate is off", func() {
		pt := setupPR(5)
		id := pt.id
		pr := startWatch(pt)
		pr.Decision, pr.BehindBy = "APPROVED", 1
		pt.gh.publish()
		ready := eventuallyTicket(id, "ready to merge", func(t api.Ticket) bool {
			return t.Status == api.TicketStatusAwaitingGate && t.StatusReason != nil && strings.Contains(*t.StatusReason, "PR #7 is ready to merge")
		})
		Expect(ready.PullRequest.RequireUpToDate).To(BeNil())
		Expect(ready.PullRequest.BehindBy).To(BeNil())
		for _, call := range pt.gh.calls() {
			Expect(call.CompareRepos).NotTo(ContainElement(pt.repoName))
		}
		// A round for GitHub's BEHIND takes a new head, without checks or a comparison.
		pr.MergeState = "BEHIND"
		pt.gh.publish()
		turn := waitForRound(id, 1)
		Expect(turn.PullRequest.Conditions).To(ConsistOf(api.PullRequestSummaryConditionsBehind))
		pr.Head = pushWork(pt, "feature.txt", "merged main")
		pr.MergeState = "CLEAN"
		pt.gh.publish()
		failure := requestTransition(pt.developer, id)
		Expect(failure.Verification.Status).To(Equal("waiting_for_pull_request"))
		Expect(latestAttempt(id).Checks).To(Or(BeNil(), HaveValue(BeEmpty())))
	})
	It("wakes the agent for a merge conflict and for a push by someone else", func() {
		pt := setupPR(5)
		id := pt.id
		pr := startWatch(pt)
		// Another commit lands on main, so the PR conflicts with it.
		runtimeCommand("sh", "-c", `cd "$0/project" && echo news > main-news.txt && git add -A && git -c user.name=Agency-Test -c user.email=agency-test@example.invalid commit -qm 'main moves on'`, testDir)
		pr.Mergeable, pr.MergeState = "CONFLICTING", "DIRTY"
		pt.gh.publish()
		turn := waitForRound(id, 1)
		Expect(turn.PullRequest.Conditions).To(ConsistOf(api.PullRequestSummaryConditionsConflict))
		Eventually(func() string { return agentLogs(turn) }, 30*time.Second, 500*time.Millisecond).Should(ContainSubstring("merge origin/main into your branch"))
		failure := requestTransition(pt.developer, id)
		Expect(failure.Verification.Error).To(HaveValue(And(ContainSubstring("in conflict with its base branch"), ContainSubstring("needs a new commit"))))
		gitIn(pt.dir, "merge", "-q", "--no-edit", "main")
		gitIn(pt.dir, "push", "-q", "origin", "HEAD:refs/heads/"+pt.branch)
		pr.Head, pr.Mergeable, pr.MergeState = gitIn(pt.dir, "rev-parse", "HEAD"), "MERGEABLE", "CLEAN"
		pt.gh.publish()
		failure = requestTransition(pt.developer, id)
		Expect(failure.Verification.Status).To(Equal("waiting_for_pull_request"))

		// Someone else pushes to the branch.
		clone := testDir + "/clone"
		runtimeCommand("git", "clone", "-q", pt.origin, clone)
		gitIn(clone, "checkout", "-q", pt.branch)
		runtimeCommand("sh", "-c", `cd "$0" && echo theirs > theirs.txt && git add -A && git -c user.name=Someone -c user.email=someone@example.invalid commit -qm 'a colleague fixes a typo' && git push -q origin HEAD:refs/heads/"$1"`, clone, pt.branch)
		pr.Head = gitIn(clone, "rev-parse", "HEAD")
		pt.gh.publish()
		turn = waitForRound(id, 2)
		Expect(turn.PullRequest.Conditions).To(ConsistOf(api.PullRequestSummaryConditionsHeadMoved))
		Eventually(func() string { return agentLogs(turn) }, 30*time.Second, 500*time.Millisecond).Should(ContainSubstring("someone else pushed"))
		failure = requestTransition(pt.developer, id)
		Expect(failure.Verification.Error).To(HaveValue(ContainSubstring("is not in your branch")))
		gitIn(pt.dir, "pull", "-q", "--no-rebase", "origin", pt.branch)
		Expect(gitIn(pt.dir, "rev-parse", "HEAD")).To(Equal(pr.Head))
		failure = requestTransition(pt.developer, id)
		Expect(failure.Verification.Status).To(Equal("waiting_for_pull_request"))
		Expect(getTicket(id).PullRequest.RoundOpen).To(BeFalse())
	})
	It("waits for a human when the pull request is closed and lets an admin start over", func() {
		pt := setupPR(5)
		id := pt.id
		pr := startWatch(pt)
		pr.State = "CLOSED"
		pt.gh.publish()
		closed := eventuallyTicket(id, "closed", func(t api.Ticket) bool { return t.Status == api.TicketStatusAwaitingInput })
		Expect(closed.StatusReason).To(HaveValue(Equal("PR #7 was closed without merging")))
		Expect(closed.PullRequest.Status).To(Equal(api.PullRequestSummaryStatusClosed))
		// The agent is not woken, and an agent cannot resume the PR.
		code, output := asAgent(pt.developer, "ticket", "pr", "resume", id)
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("403"))
		resumed := command("ticket", "pr", "resume", id, "-m", "Reviewers rejected the approach; do it differently and open a new PR", "-o", "json")
		Expect(resumed).To(ContainSubstring(`"status":"abandoned"`))
		turn := waitForTurn(id, "developer", "pull_request")
		Eventually(func() string { return agentLogs(turn) }, 30*time.Second, 500*time.Millisecond).Should(And(ContainSubstring("start over"), ContainSubstring("Reviewers rejected the approach")))
		head := pushWork(pt, "feature.txt", "second attempt")
		pt.gh.open(8, pt.branch, head)
		failure := requestTransition(pt.developer, id)
		Expect(failure.Verification.Status).To(Equal("waiting_for_pull_request"))
		Expect(failure.Verification.PullRequest.Number).To(Equal(8))
		Expect(failure.Verification.PullRequest.Round).To(Equal(0))
		fresh := getTicket(id)
		Expect(fresh.PullRequest.Number).To(Equal(8))
		Expect(fresh.PullRequest.Status).To(Equal(api.PullRequestSummaryStatusWatching))
	})
	It("lets an admin move a ticket on after its pull request was closed", func() {
		pt := setupPR(5)
		id := pt.id
		pr := startWatch(pt)
		code, output := run("ticket", "transition", id)
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("Merge or close it on GitHub first"))
		pr.State = "CLOSED"
		pt.gh.publish()
		eventuallyTicket(id, "closed", func(t api.Ticket) bool { return t.Status == api.TicketStatusAwaitingInput })
		moved := command("ticket", "transition", id, "-o", "json")
		Expect(moved).To(ContainSubstring(`"stage":"testing"`))
		current := eventuallyTicket(id, "handed to the tester", func(t api.Ticket) bool {
			return t.Handoff != nil && t.Handoff.Status == "sent" && t.Agent != nil && t.Agent.Name != nil && *t.Agent.Name == "tester"
		})
		Expect(current.PullRequest.Status).To(Equal(api.PullRequestSummaryStatusAbandoned))
		Expect(current.Verification.Actor).To(HaveValue(HavePrefix("admin/")))
	})
	It("escalates to an admin on request and when the round limit is reached, and resumes", func() {
		pt := setupPR(2)
		id := pt.id
		pr := startWatch(pt)
		now := time.Now()
		pr.Threads = []ghThread{{ID: "TH1", Comments: []ghComment{alice("c1", "Why is this needed?", now.Add(-time.Hour))}}}
		pt.gh.publish()
		turn := waitForRound(id, 1)
		// Only the stage agent escalates.
		code, output := run("ticket", "pr", "escalate", id, "-m", "I am the admin")
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("403"))
		var escalated api.PullRequestSummary
		Expect(json.Unmarshal([]byte(agentCommand(pt.developer, "ticket", "pr", "escalate", id, "-m", "CI is broken on main", "-o", "json")), &escalated)).To(Succeed())
		Expect(escalated.Status).To(Equal(api.PullRequestSummaryStatusEscalated))
		stopped := getTicket(id)
		Expect(stopped.Status).To(Equal(api.TicketStatusAwaitingGate))
		Expect(stopped.StatusReason).To(HaveValue(ContainSubstring("the developer agent asks for help: CI is broken on main")))
		failure := requestTransition(pt.developer, id)
		Expect(failure.Verification.Status).To(Equal("waiting_for_pull_request"))
		Expect(failure.Verification.Error).To(HaveValue(ContainSubstring("escalated")))
		code, output = asAgent(pt.developer, "ticket", "pr", "resume", id)
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("403"))
		command("ticket", "pr", "resume", id, "-m", "main is repaired, answer the reviewer")
		turn = waitForRound(id, 2)
		Eventually(func() string { return agentLogs(turn) }, 30*time.Second, 500*time.Millisecond).Should(And(ContainSubstring("main is repaired"), ContainSubstring("Message from admin/")))
		pr.Threads[0].Comments = append(pr.Threads[0].Comments, ghComment{ID: "c2", Author: "agency-bot", Body: "It removes a race.", Database: 5002, At: now.Add(time.Minute)})
		pt.gh.publish()
		failure = requestTransition(pt.developer, id)
		Expect(failure.Verification.Status).To(Equal("waiting_for_pull_request"))
		// The reviewer is not convinced: a third round is needed, but only two are allowed.
		pr.Threads[0].Comments = append(pr.Threads[0].Comments, alice("c3", "That does not answer my question.", now.Add(2*time.Minute)))
		pt.gh.publish()
		limited := eventuallyTicket(id, "round limit", func(t api.Ticket) bool {
			return t.Status == api.TicketStatusAwaitingGate && t.StatusReason != nil && strings.Contains(*t.StatusReason, "all 2 rounds used")
		})
		Expect(limited.PullRequest.Status).To(Equal(api.PullRequestSummaryStatusEscalated))
		Expect(limited.PullRequest.Round).To(Equal(2))
		command("ticket", "pr", "resume", id, "--rounds", "3", "-m", "answer her directly")
		turn = waitForRound(id, 3)
		Expect(turn.PullRequest.MaxRounds).To(Equal(5))
	})
	It("keeps a pull request round open across a server restart", Label("restart"), func() {
		pt := setupPR(5)
		id := pt.id
		pr := startWatch(pt)
		now := time.Now()
		pr.Threads = []ghThread{{ID: "TH1", Comments: []ghComment{alice("c1", "Please add a test", now.Add(-time.Hour))}}}
		pt.gh.publish()
		turn := waitForRound(id, 1)
		Expect(agencyContainer.Stop(ctx, nil)).To(Succeed())
		Expect(agencyContainer.Start(ctx)).To(Succeed())
		restarted := getTicket(id)
		Expect(restarted.PullRequest.RoundOpen).To(BeTrue())
		Expect(restarted.PullRequest.Round).To(Equal(1))
		Expect(restarted.PullRequest.Items).To(HaveLen(1))
		Expect(agentLogs(turn)).To(ContainSubstring("Please add a test"))
		pr.Threads[0].Comments = append(pr.Threads[0].Comments, ghComment{ID: "c2", Author: "agency-bot", Body: "Added in the next commit.", Database: 5002, At: now.Add(time.Minute)})
		head := pushWork(pt, "feature.txt", "add a test")
		pr.Head = head
		pt.gh.publish()
		failure := requestTransition(pt.developer, id)
		Expect(failure.Verification.Status).To(Equal("waiting_for_pull_request"))
		// Polling resumes after the restart and sees the merge.
		pr.State, pr.Merged, pr.MergedBy, pr.MergeCommit = "MERGED", true, "alice", strings.Repeat("d", 40)
		pt.gh.publish()
		eventuallyTicket(id, "moved to testing", func(t api.Ticket) bool { return t.Stage != nil && *t.Stage == "testing" })
	})
	It("keeps a review in progress across a server restart", Label("restart"), func() {
		rt := setupReview(2)
		id := rt.id
		commitWork(rt, "design.md", "# Design")
		requestTransition(rt.developer, id)
		reviewer := agentEnv(id, "reviewer", waitForTurn(id, "reviewer", "review_request").Handoff.Id)
		addFinding(reviewer, id, "blocking", "design.md", "Unfinished section")
		Expect(agencyContainer.Stop(ctx, nil)).To(Succeed())
		Expect(agencyContainer.Start(ctx)).To(Succeed())
		round := showReview(reviewer, id)
		Expect(round.Status).To(Equal(api.ReviewStatusReviewing))
		Expect(round.Findings).To(HaveLen(1))
		Expect(round.Findings[0].Status).To(Equal(api.FindingStatusPending))
		var submitted api.Review
		Expect(json.Unmarshal([]byte(agentCommand(reviewer, "ticket", "review", "submit", id, "-o", "json")), &submitted)).To(Succeed())
		Expect(submitted.Status).To(Equal(api.ReviewStatusChangesRequested))
		turn := waitForTurn(id, "developer", "review_response")
		Expect(turn.Review.Round).To(Equal(1))
		Expect(turn.Review.OpenBlockingFindings).To(Equal(1))
	})
	It("retains its real Paseo assignment and workspace across a dependency container restart", Label("restart"), func() {
		id := dispatchRuntime()
		before := getTicket(id)
		Expect(container.Stop(ctx, nil)).To(Succeed())
		Expect(container.Start(ctx)).To(Succeed())
		after := getTicket(id)
		Expect(after.Agent.AgentId).To(Equal(before.Agent.AgentId))
		Expect(after.Agent.WorkspaceId).To(Equal(before.Agent.WorkspaceId))
		Expect(after.Stage).To(HaveValue(Equal("design")))
		Expect(inspectAgent(after.Agent.AgentId).ID).To(Equal(after.Agent.AgentId))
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
		Expect(project.ApiVersion).To(Equal("agency/v1"))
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
		Expect(project.Spec.AgentRuntime.Paseo.ProjectKey).To(HaveValue(Equal("remote:github.com/example/project")))
		// Without an explicit key it is inferred from spec.repository.
		inferred := strings.Replace(string(fixture), "spec:\n", "spec:\n  agentRuntime:\n    type: paseo\n", 1)
		inferred = strings.Replace(inferred, "github.com/example/project", "github.com/example/inferred", 1)
		Expect(copyData([]byte(inferred), "/tmp/key.yaml", 0644)).To(Succeed())
		command("apply", "-f", "/tmp/key.yaml")
		Expect(json.Unmarshal([]byte(command("project", "show", "integration", "-o", "json")), &project)).To(Succeed())
		Expect(project.Spec.Repository).To(Equal("github.com/example/inferred"))
		Expect(project.Spec.AgentRuntime.Paseo.ProjectKey).To(HaveValue(Equal("remote:github.com/example/inferred")))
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
		Expect(agencyContainer.Stop(ctx, nil)).To(Succeed())
		Expect(agencyContainer.Start(ctx)).To(Succeed())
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
	It("stores a QA video with its type, serves it inline and answers range requests", func() {
		apply("workflow")
		id := create()
		video, err := os.ReadFile("testdata/qa.webm")
		Expect(err).NotTo(HaveOccurred())
		// No /etc/mime.types is needed: the CLI knows .webm and .md itself.
		Expect(copyData(video, "/tmp/qa-flow.webm", 0644)).To(Succeed())
		var attachment, markdown api.Attachment
		Expect(json.Unmarshal([]byte(command("ticket", "attachment", "upload", id, "/tmp/qa-flow.webm", "-o", "json")), &attachment)).To(Succeed())
		Expect(attachment.Mime).To(Equal("video/webm"))
		Expect(attachment.Size).To(Equal(int64(len(video))))
		Expect(copyData([]byte("1. Open the board.\n"), "/tmp/qa-flow.md", 0644)).To(Succeed())
		Expect(json.Unmarshal([]byte(command("ticket", "attachment", "upload", id, "/tmp/qa-flow.md", "-o", "json")), &markdown)).To(Succeed())
		Expect(markdown.Mime).To(Equal("text/markdown"))
		// A file that is not a WebM video is refused under the video type.
		Expect(copyData([]byte("<html>"), "/tmp/fake.webm", 0644)).To(Succeed())
		code, output := run("ticket", "attachment", "upload", id, "/tmp/fake.webm")
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("content is not a WebM video"))
		script := `const base = process.env.AGENCY_SERVER + "/api/v1/tickets/" + process.argv[1] + "/attachments/" + process.argv[2];
const headers = {authorization: "Bearer " + process.env.AGENCY_TOKEN};
const show = async (extra) => { const r = await fetch(base, {headers: {...headers, ...extra}}); const body = Buffer.from(await r.arrayBuffer());
  return {status: r.status, range: r.headers.get("content-range"), ranges: r.headers.get("accept-ranges"), disposition: r.headers.get("content-disposition"), csp: r.headers.get("content-security-policy"), nosniff: r.headers.get("x-content-type-options"), type: r.headers.get("content-type"), bytes: body.toString("hex")}; };
console.log(JSON.stringify({whole: await show({}), part: await show({range: "bytes=0-3"}), tail: await show({range: "bytes=-4"}), past: await show({range: "bytes=99999999-"})}));`
		var served map[string]struct {
			Status      int     `json:"status"`
			Range       *string `json:"range"`
			Ranges      string  `json:"ranges"`
			Disposition string  `json:"disposition"`
			CSP         string  `json:"csp"`
			Nosniff     string  `json:"nosniff"`
			Type        string  `json:"type"`
			Bytes       string  `json:"bytes"`
		}
		Expect(json.Unmarshal([]byte(runtimeCommand("node", "--input-type=module", "-e", script, id, strconv.FormatInt(attachment.Id, 10))), &served)).To(Succeed())
		whole := served["whole"]
		Expect(whole.Status).To(Equal(200))
		Expect(whole.Bytes).To(Equal(hex.EncodeToString(video)))
		Expect(whole.Type).To(Equal("video/webm"))
		Expect(whole.Ranges).To(Equal("bytes"))
		Expect(whole.Disposition).To(HavePrefix("inline;"))
		Expect(whole.CSP).To(ContainSubstring("media-src 'self'"))
		Expect(whole.Nosniff).To(Equal("nosniff"))
		Expect(served["part"].Status).To(Equal(206))
		Expect(served["part"].Bytes).To(Equal(hex.EncodeToString(video[:4])))
		Expect(*served["part"].Range).To(Equal(fmt.Sprintf("bytes 0-3/%d", len(video))))
		Expect(served["tail"].Bytes).To(Equal(hex.EncodeToString(video[len(video)-4:])))
		Expect(served["past"].Status).To(Equal(416))
		// Other attachments keep the download headers.
		Expect(json.Unmarshal([]byte(runtimeCommand("node", "--input-type=module", "-e", script, id, strconv.FormatInt(markdown.Id, 10))), &served)).To(Succeed())
		Expect(served["whole"].Disposition).To(HavePrefix("attachment;"))
		Expect(served["whole"].CSP).To(Equal("default-src 'none'; sandbox"))
	})
	It("requires a QA video before a stage with an attachment check moves on", func() {
		workflow := fmt.Sprintf(`apiVersion: agency/v1
kind: Project
metadata:
  project: runtime
spec:
  repository: github.com/example/project
  agentRuntime: {type: paseo, paseo: {projectKey: %s}}
  agents:
    - name: developer
      provider: {kind: mock, mock: {model: e2e-fast-stream, mode: load-test}}
      prompt: Developer standing instructions.
  workflows:
    feature:
      stages:
        - name: qa
          agent: developer
          prompt: Record the changed flow and attach it.
          verification:
            checks:
              - name: qa-video
                kind: attachment
                attachment:
                  types: [video/webm, video/mp4]
            gates:
              - name: human
`, projectKey)
		Expect(copyData([]byte(workflow), "/test/runtime.yaml", 0644)).To(Succeed())
		command("apply", "-f", "/test/runtime.yaml")
		var ticket api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "create", "--project", "runtime", "--workflow", "feature", "--title", "Record a QA video", "-o", "json")), &ticket)).To(Succeed())
		id := strconv.FormatInt(ticket.Id, 10)
		var receipt api.LaunchDispatchReceipt
		Expect(json.Unmarshal([]byte(command("ticket", "dispatch", id, "-o", "json")), &receipt)).To(Succeed())
		worker := agentEnv(id, "developer", receipt.DispatchId)
		Expect(agentCommand(worker, "ticket", "show", id)).To(ContainSubstring("- qa-video: an attachment of type video/webm or video/mp4 uploaded in this stage"))

		failure := requestTransition(worker, id)
		Expect(failure.Verification.Status).To(Equal("failed"))
		Expect(failure.Error).To(And(ContainSubstring("no attachment of type video/webm or video/mp4 was uploaded in stage qa"), ContainSubstring("agency ticket attachment upload "+id)))
		Expect(*failure.Verification.Checks).To(HaveLen(1))
		Expect((*failure.Verification.Checks)[0].Kind).To(Equal("attachment"))
		Expect((*failure.Verification.Checks)[0].Status).To(Equal("failed"))
		Expect(getTicket(id).Stage).To(HaveValue(Equal("qa")))

		video, err := os.ReadFile("testdata/qa.webm")
		Expect(err).NotTo(HaveOccurred())
		Expect(copyData(video, "/tmp/qa-flow.webm", 0644)).To(Succeed())
		agentCommand(worker, "ticket", "attachment", "upload", id, sandboxPath("/tmp/qa-flow.webm"))
		failure = requestTransition(worker, id)
		Expect(failure.Verification.Status).To(Equal("waiting_for_human"), "the evidence passes, so the human gate is next")
		checks := *failure.Verification.Checks
		Expect(checks).To(HaveLen(1))
		Expect(checks[0].Status).To(Equal("passed"))
		Expect(checks[0].Stdout).To(ContainSubstring("qa-flow.webm video/webm"))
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
		Expect(agencyContainer.Stop(ctx, nil)).To(Succeed())
		Expect(agencyContainer.Start(ctx)).To(Succeed())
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
		Expect(agencyContainer.Stop(ctx, nil)).To(Succeed())
		Expect(agencyContainer.Start(ctx)).To(Succeed())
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

	// The project lead specs act as the lead and the workers: they mint the
	// credentials Agency gives their sessions and run the real CLI against the real
	// server and Paseo's mock provider. Every message still travels through Agency.
	// retro is an optional spec.retro line, such as "  retro: {notifyLead: true}\n".
	leadWorkflow := func(withLead bool, retro ...string) {
		lead := ""
		if withLead {
			lead = "  lead:\n    agent: lead\n    prompt: PROJECT-LEAD-PROMPT prefer finishing features.\n"
		}
		workflow := fmt.Sprintf(`apiVersion: agency/v1
kind: Project
metadata:
  project: runtime
spec:
  repository: github.com/example/project
  agentRuntime: {type: paseo, paseo: {projectKey: %s}}
%s  agents:
    - name: lead
      provider: {kind: mock, mock: {model: e2e-fast-stream, mode: load-test}}
      prompt: Lead standing instructions.
    - name: developer
      provider: {kind: mock, mock: {model: e2e-fast-stream, mode: load-test}}
      prompt: Developer standing instructions.
%s  workflows:
    feature:
      stages:
        - name: design
          agent: developer
          prompt: Design the change.
        - name: implement
          agent: developer
          prompt: Implement the change.
`, projectKey, strings.Join(retro, ""), lead)
		Expect(copyData([]byte(workflow), "/test/runtime.yaml", 0644)).To(Succeed())
		command("apply", "-f", "/test/runtime.yaml")
	}
	leadEnvFor := func(project, session string) string {
		now := time.Now()
		token, err := auth.Sign([]byte(os.Getenv("AGENCY_INTEGRATION_SIGNING_KEY")), auth.Claims{Issuer: auth.Issuer, Audience: auth.Audience, Subject: auth.Subject("project", project, "lead", "lead"), Role: "project_lead", Scope: "projects:read tickets:read tickets:manage workers:manage", SessionID: session, IssuedAt: now.Unix(), ExpiresAt: now.Add(time.Hour).Unix(), ID: "integration-lead-" + session})
		Expect(err).NotTo(HaveOccurred())
		return "AGENCY_TOKEN=" + token
	}
	startLead := func(replace bool) (api.LeadReceipt, string) {
		args := []string{"project", "lead", "start", "runtime", "-o", "json"}
		if replace {
			args = append(args, "--replace")
		}
		var receipt api.LeadReceipt
		Expect(json.Unmarshal([]byte(command(args...)), &receipt)).To(Succeed())
		// Ending the session stops its agent; the spec's project cleanup does the rest.
		DeferCleanup(func() { _, _ = run("project", "lead", "stop", "runtime") })
		return receipt, leadEnvFor(runtimeName, receipt.SessionId)
	}
	agentLog := func(agentID string) string {
		return agentTimeline(agentID)
	}
	eventuallyLogs := func(agentID string, parts ...string) {
		Eventually(func() string { return agentLog(agentID) }, 60*time.Second, 500*time.Millisecond).Should(And(func() []types.GomegaMatcher {
			var matchers []types.GomegaMatcher
			for _, p := range parts {
				matchers = append(matchers, ContainSubstring(p))
			}
			return matchers
		}()...))
	}
	asLead := func(env string, args ...string) (int, string) { return asAgent(env, args...) }
	// A ticket the lead dispatches: the test then acts as its worker.
	leadTicket := func(lead string) (string, string, string) {
		var id string
		var created api.Ticket
		Expect(json.Unmarshal([]byte(agentCommand(lead, "ticket", "create", "--workflow", "feature", "--title", "From the lead", "-o", "json")), &created)).To(Succeed())
		id = strconv.FormatInt(created.Id, 10)
		var receipt api.LaunchDispatchReceipt
		Expect(json.Unmarshal([]byte(agentCommand(lead, "ticket", "dispatch", id, "-o", "json")), &receipt)).To(Succeed())
		Expect(getTicket(id).Stage).To(HaveValue(Equal("design")))
		return id, agentEnv(id, "developer", receipt.DispatchId), receipt.AgentId
	}
	askQuestion := func(worker, id, text string) {
		var asked map[string]any
		Expect(json.Unmarshal([]byte(agentCommand(worker, "ticket", "question", "ask", id, "-m", text, "-o", "json")), &asked)).To(Succeed())
		Expect(asked["next_action"]).To(Equal("yield"))
	}
	It("does not start a lead on apply, then starts it in the project's main directory with only Agency's settings", func() {
		leadWorkflow(true)
		code, output := run("project", "lead", "show", "runtime")
		Expect(code).To(Equal(0), output)
		Expect(output).To(And(ContainSubstring("running: false"), ContainSubstring("No lead is running"), Not(ContainSubstring("ticket not found"))))
		receipt, lead := startLead(false)
		Expect(receipt.Workspace.Directory).To(Equal(testDir + "/project"))
		Expect(receipt.AgentRuntime).To(Equal("paseo"))
		var state api.LeadState
		Expect(json.Unmarshal([]byte(command("project", "lead", "show", "runtime", "-o", "json")), &state)).To(Succeed())
		Expect(state.Session).NotTo(BeNil())
		Expect(state.Session.Status).To(Equal(api.LeadSessionStatus("active")))
		Expect(state.Session.AgentId).To(Equal(receipt.AgentId))
		inspected := inspectAgent(receipt.AgentId)
		Expect(inspected.Cwd).To(Equal(testDir + "/project"))
		Expect(inspected.Provider).To(Equal("mock"))
		// No worktree and no new branch: the lead sees what the admin sees.
		worktrees := runtimeCommand("git", "-C", testDir+"/project", "worktree", "list", "--porcelain")
		Expect(strings.Count(worktrees, "worktree ")).To(Equal(1), worktrees)
		Expect(strings.TrimSpace(runtimeCommand("git", "-C", testDir+"/project", "branch", "--format=%(refname:short)"))).To(Equal("main"))
		for _, label := range []string{"agency-lead=" + receipt.SessionId, "agency-project=" + runtimeName, "agency-server=http://agency:8080"} {
			key, value, _ := strings.Cut(label, "=")
			ids := agentsWithLabel(key, value)
			// The project and lead labels are unique to this spec; the server label is shared.
			if strings.HasPrefix(label, "agency-server=") {
				Expect(ids).To(ContainElement(receipt.AgentId), label)
				continue
			}
			Expect(ids).To(Equal([]string{receipt.AgentId}), label)
		}
		eventuallyLogs(receipt.AgentId, "Agency project lead", "PROJECT-LEAD-PROMPT", "Lead standing instructions.", "Never use Paseo")
		// The lead's AGENCY_SERVER comes from its session environment, not the message.
		Expect(agentLog(receipt.AgentId)).NotTo(ContainSubstring("AGENCY_SERVER"))
		// One lead per project: a second start needs --replace and kills the old credential.
		code, output = run("project", "lead", "start", "runtime")
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("409"))
		code, output = asLead(lead, "project", "show", runtimeName)
		Expect(code).To(Equal(0), output)
		second, secondEnv := startLead(true)
		Expect(second.SessionId).NotTo(Equal(receipt.SessionId))
		Expect(second.Workspace.Directory).To(Equal(testDir + "/project"))
		code, output = asLead(lead, "project", "show", runtimeName)
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("401"))
		code, output = asLead(secondEnv, "project", "show")
		Expect(code).To(Equal(0), output)
		// Stopping never archives the shared main-directory workspace.
		command("project", "lead", "stop", "runtime")
		code, output = asLead(secondEnv, "project", "show")
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("401"))
		var found bool
		for _, w := range activeWorkspaces(true) {
			found = found || w.ID == second.Workspace.WorkspaceId
		}
		Expect(found).To(BeTrue(), "the main directory workspace must survive stopping the lead")
		code, output = run("project", "lead", "show", "runtime")
		Expect(code).To(Equal(0), output)
		Expect(output).To(ContainSubstring("No lead is running"))
		code, output = run("project", "lead", "stop", "runtime")
		Expect(code).NotTo(Equal(0))
		Expect(output).To(And(ContainSubstring("404"), ContainSubstring("no lead is running")))
	})
	It("lets the lead create, edit, delete and dispatch tickets of its own project and denies it everything else", func() {
		leadWorkflow(true)
		_, lead := startLead(false)
		var created api.Ticket
		Expect(json.Unmarshal([]byte(agentCommand(lead, "ticket", "create", "--workflow", "feature", "--title", "Groomed ticket", "--description", "First draft", "-o", "json")), &created)).To(Succeed())
		id := strconv.FormatInt(created.Id, 10)
		Expect(created.Project).To(HaveValue(Equal(runtimeName)))
		Expect(created.CreatedBy).To(HaveValue(Equal(auth.Subject("project", runtimeName, "lead", "lead"))))
		var edited api.Ticket
		Expect(json.Unmarshal([]byte(agentCommand(lead, "ticket", "edit", id, "--title", "Groomed and edited", "--description", "Second draft", "-o", "json")), &edited)).To(Succeed())
		Expect(edited.Title).To(Equal("Groomed and edited"))
		Expect(edited.Description).To(Equal("Second draft"))
		Expect(agentCommand(lead, "ticket", "list", "--status", "backlog")).To(ContainSubstring("Groomed and edited"))
		var board api.Board
		Expect(json.Unmarshal([]byte(agentCommand(lead, "ticket", "list", "-o", "json")), &board)).To(Succeed())
		Expect(*board.Projects).To(HaveLen(1))

		// A second project and its ticket: the lead cannot see or touch them.
		fixture, err := os.ReadFile("testdata/runtime.yaml")
		Expect(err).NotTo(HaveOccurred())
		otherName := runtimeName + "-other"
		Expect(copyData([]byte(strings.ReplaceAll(strings.ReplaceAll(string(fixture), "project: runtime", "project: "+otherName), "PROJECT_KEY", projectKey)), "/tmp/other.yaml", 0644)).To(Succeed())
		command("apply", "-f", "/tmp/other.yaml")
		var foreign api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "create", "--project", otherName, "--workflow", "feature", "--title", "Not yours", "-o", "json")), &foreign)).To(Succeed())
		foreignID := strconv.FormatInt(foreign.Id, 10)
		for _, args := range [][]string{
			{"ticket", "show", foreignID}, {"ticket", "edit", foreignID, "--title", "x"}, {"ticket", "archive", foreignID}, {"ticket", "delete", foreignID}, {"ticket", "dispatch", foreignID},
			{"ticket", "message", "send", foreignID, "-m", "x"}, {"ticket", "question", "list", "--project", otherName}, {"project", "show", otherName},
		} {
			code, output := asLead(lead, args...)
			Expect(code).NotTo(Equal(0), strings.Join(args, " "))
			Expect(output).To(Or(ContainSubstring("404"), ContainSubstring("403")), strings.Join(args, " "))
		}
		code, output := asLead(lead, "ticket", "create", "--project", otherName, "--workflow", "feature", "--title", "Elsewhere")
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("403"))
		// The lead deletes tickets of its own project.
		var mistake api.Ticket
		Expect(json.Unmarshal([]byte(agentCommand(lead, "ticket", "create", "--workflow", "feature", "--title", "Created by mistake", "-o", "json")), &mistake)).To(Succeed())
		mistakeID := strconv.FormatInt(mistake.Id, 10)
		agentCommand(lead, "ticket", "delete", mistakeID)
		code, output = run("ticket", "show", mistakeID)
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("404"))
		// Admin powers stay with admins.
		for _, args := range [][]string{{"ticket", "transition", id}, {"apply", "-f", testDir + "/runtime.yaml"}, {"project", "lead", "stop", "runtime"}} {
			code, output := asLead(lead, args...)
			Expect(code).NotTo(Equal(0), strings.Join(args, " "))
			Expect(output).To(ContainSubstring("403"), strings.Join(args, " "))
		}
		// Dispatch takes a base only.
		code, output = asLead(lead, "ticket", "dispatch", id, "--paseo-mode", "bypassPermissions")
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("400"))
		var receipt api.LaunchDispatchReceipt
		Expect(json.Unmarshal([]byte(agentCommand(lead, "ticket", "dispatch", id, "--base", "main", "-o", "json")), &receipt)).To(Succeed())
		Expect(receipt.Workspace.Directory).To(HavePrefix("/test/worktrees/"))
		dispatched := getTicket(id)
		Expect(dispatched.Agent).NotTo(BeNil())
		code, output = asLead(lead, "ticket", "edit", id, "--title", "Too late")
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("409"))
	})
	// The retro specs run a ticket through a reviewed design, an implementation
	// and a tester's stage to done, acting as the agents with their own
	// credentials, and look at what each Paseo session was sent.
	type retroTicket struct {
		id                                string
		developer, tester, reviewer       string
		developerID, testerID, reviewerID string
	}
	retroBlock := func(enabled bool) string {
		return fmt.Sprintf("  retro: {enabled: %t, prompt: PROJECT-RETRO-PROMPT}\n", enabled)
	}
	// reachRetroDone moves a new ticket to its last stage and returns it. The
	// final transition to done is left to the caller.
	reachRetroStage := func(retro string) retroTicket {
		workflow := fmt.Sprintf(`apiVersion: agency/v1
kind: Project
metadata:
  project: runtime
spec:
  repository: github.com/example/project
  agentRuntime: {type: paseo, paseo: {projectKey: %s}}
%s  agents:
    - name: developer
      provider: {kind: mock, mock: {model: e2e-fast-stream, mode: load-test}}
      prompt: Developer standing instructions.
    - name: tester
      provider: {kind: mock, mock: {model: e2e-fast-stream, mode: load-test}}
      prompt: Independent tester standing instructions.
    - name: reviewer
      provider: {kind: mock, mock: {model: e2e-fast-stream, mode: load-test}}
      prompt: Reviewer standing instructions.
  workflows:
    feature:
      stages:
        - name: design
          agent: developer
          prompt: Write the design.
          verification:
            execution: worker-workspace
            review:
              maxRounds: 2
              reviewers:
                - name: design-review
                  agent: reviewer
                  prompt: REVIEW-INSTRUCTIONS check the design.
        - name: implement
          agent: developer
          prompt: Implement the design.
        - name: testing
          agent: tester
          prompt: Test the change.
`, projectKey, retro)
		Expect(copyData([]byte(workflow), "/test/runtime.yaml", 0644)).To(Succeed())
		command("apply", "-f", "/test/runtime.yaml")
		var ticket api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "create", "--project", "runtime", "--workflow", "feature", "--title", "Retro ticket", "-o", "json")), &ticket)).To(Succeed())
		id := strconv.FormatInt(ticket.Id, 10)
		var receipt api.LaunchDispatchReceipt
		Expect(json.Unmarshal([]byte(command("ticket", "dispatch", id, "-o", "json")), &receipt)).To(Succeed())
		rt := reviewTicket{id: id, dir: receipt.Workspace.Directory, dispatch: receipt.DispatchId, developer: agentEnv(id, "developer", receipt.DispatchId)}
		commitWork(rt, "design.md", "# Design")
		requestTransition(rt.developer, id)
		turn := waitForTurn(id, "reviewer", "review_request")
		reviewer := agentEnv(id, "reviewer", turn.Handoff.Id)
		agentCommand(reviewer, "ticket", "review", "submit", id)
		waitForTurn(id, "developer", "review_result")
		agentCommand(rt.developer, "ticket", "transition", id)
		agentCommand(rt.developer, "ticket", "transition", id)
		var assigned api.Ticket
		Eventually(func() bool {
			assigned = getTicket(id)
			return assigned.Handoff != nil && assigned.Handoff.Status == "sent" && assigned.Agent != nil && assigned.Agent.Name != nil && *assigned.Agent.Name == "tester"
		}, 60*time.Second, 200*time.Millisecond).Should(BeTrue())
		out := retroTicket{id: id, developer: rt.developer, reviewer: reviewer, tester: agentEnv(id, "tester", assigned.Handoff.Id)}
		for _, a := range *assigned.Agents {
			switch *a.Name {
			case "developer":
				out.developerID = a.AgentId
			case "tester":
				out.testerID = a.AgentId
			case "reviewer":
				out.reviewerID = a.AgentId
			}
		}
		Expect(out.developerID).NotTo(BeEmpty())
		Expect(out.testerID).NotTo(BeEmpty())
		return out
	}
	// retroAsks counts the retro requests in a session's conversation.
	retroAsks := func(sessionID string) int {
		return strings.Count(agentTimeline(sessionID), "Agency retro request ")
	}
	eventuallySentRetroRequests := func(id string, n int) []api.RetroRequest {
		var requests []api.RetroRequest
		Eventually(func() bool {
			requests = nil
			if t := getTicket(id); t.RetroRequests != nil {
				requests = *t.RetroRequests
			}
			if len(requests) != n {
				return false
			}
			for _, r := range requests {
				if r.Status != api.RetroRequestStatusSent {
					return false
				}
			}
			return true
		}, 60*time.Second, 200*time.Millisecond).Should(BeTrue(), "retro requests: %+v", requests)
		return requests
	}
	It("asks each stage agent of a finished ticket once for a retro, never a reviewer, and accepts it from the released session", func() {
		rt := reachRetroStage(retroBlock(true))
		agentCommand(rt.tester, "ticket", "transition", rt.id)
		Expect(getTicket(rt.id).Stage).To(HaveValue(Equal("done")))
		requests := eventuallySentRetroRequests(rt.id, 2)
		names := []string{requests[0].AgentName, requests[1].AgentName}
		Expect(names).To(ConsistOf("developer", "tester"))
		Eventually(func() string { return agentTimeline(rt.developerID) }, 30*time.Second, 500*time.Millisecond).Should(ContainSubstring("Agency retro request"))
		Eventually(func() string { return agentTimeline(rt.testerID) }, 30*time.Second, 500*time.Millisecond).Should(ContainSubstring("Agency retro request"))
		for _, session := range []string{rt.developerID, rt.testerID} {
			timeline := agentTimeline(session)
			Expect(timeline).To(And(ContainSubstring("PROJECT-RETRO-PROMPT"), ContainSubstring("Facts Agency recorded for this ticket:"), ContainSubstring("Stages: design"),
				ContainSubstring("Review of design: 1 round of 2"), ContainSubstring("agency ticket retro submit "+rt.id)))
		}
		Expect(retroAsks(rt.developerID)).To(Equal(1))
		Expect(retroAsks(rt.testerID)).To(Equal(1))
		Expect(rt.reviewerID).NotTo(BeEmpty(), "the reviewer had a session on the ticket")
		Expect(retroAsks(rt.reviewerID)).To(Equal(0))
		done := getTicket(rt.id)
		Expect(done.Status).To(Equal(api.TicketStatusDone))
		Expect(done.StatusReason).To(BeNil())
		Expect(command("ticket", "show", rt.id)).To(ContainSubstring("Agency asked 2 agents for a retro:"))

		// The released developer submits with its own credential; nobody else can.
		Expect(json.Unmarshal([]byte(agentCommand(rt.developer, "ticket", "retro", "submit", rt.id, "-m", "The design stage did not say where docs live.", "-o", "json")), &api.TicketRetro{})).To(Succeed())
		retros := getTicket(rt.id)
		for _, r := range *retros.RetroRequests {
			if r.AgentName == "developer" {
				Expect(r.Retros).To(Equal([]string{"R1"}))
			} else {
				Expect(r.Retros).To(BeEmpty())
			}
		}
		var list []api.TicketRetro
		Expect(json.Unmarshal([]byte(command("ticket", "retro", "list", rt.id, "-o", "json")), &list)).To(Succeed())
		Expect(list).To(HaveLen(1))
		Expect(list[0].Stage).To(Equal("done"))
		Expect(list[0].AgentName).To(HaveValue(Equal("developer")))
		code, output := asAgent(rt.reviewer, "ticket", "retro", "submit", rt.id, "-m", "I was never asked.")
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("403"))
		code, output = asAgent(rt.developer, "ticket", "show", rt.id)
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("403"))
		// Asking again leaves the sessions alone.
		Expect(command("ticket", "retro", "request", rt.id)).To(ContainSubstring("retro_request_list"))
		Consistently(func() int { return retroAsks(rt.developerID) + retroAsks(rt.testerID) }, quietWindow, 500*time.Millisecond).Should(Equal(2))

		// The tester has not answered, so archiving waits for it unless forced.
		code, output = run("ticket", "archive", rt.id)
		Expect(code).NotTo(Equal(0))
		Expect(output).To(And(ContainSubstring("409"), ContainSubstring("1 outstanding retro request"), ContainSubstring("tester"), ContainSubstring("--force")))
		Expect(getTicket(rt.id).ArchivedAt).To(BeNil())
		// Archiving stops it for good.
		command("ticket", "archive", rt.id, "--force")
		code, output = asAgent(rt.developer, "ticket", "retro", "submit", rt.id, "-m", "Too late.")
		Expect(code).NotTo(Equal(0), output)
		code, output = run("ticket", "retro", "request", rt.id)
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("409"))
	})
	It("refuses to archive a done ticket while its retros are outstanding, and archives it once they arrive or with --force", func() {
		rt := reachRetroStage(retroBlock(true))
		agentCommand(rt.tester, "ticket", "transition", rt.id)
		eventuallySentRetroRequests(rt.id, 2)
		Expect(*getTicket(rt.id).RetroPending).To(Equal(2))
		code, output := run("ticket", "archive", rt.id)
		Expect(code).NotTo(Equal(0))
		Expect(output).To(And(ContainSubstring("409"), ContainSubstring("2 outstanding retro requests"), ContainSubstring("developer"), ContainSubstring("tester"), ContainSubstring("--force")))
		Expect(getTicket(rt.id).ArchivedAt).To(BeNil())
		// One answer still leaves the other outstanding.
		agentCommand(rt.developer, "ticket", "retro", "submit", rt.id, "-m", "Developer retro.")
		Expect(*getTicket(rt.id).RetroPending).To(Equal(1))
		code, output = run("ticket", "archive", rt.id)
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("1 outstanding retro request"))
		agentCommand(rt.tester, "ticket", "retro", "submit", rt.id, "-m", "Tester retro.")
		Expect(getTicket(rt.id).RetroPending).To(BeNil())
		var archived api.ArchiveResult
		Expect(json.Unmarshal([]byte(command("ticket", "archive", rt.id, "-o", "json")), &archived)).To(Succeed())
		Expect(archived.Ticket.Status).To(Equal(api.TicketStatusArchived))

		// --force archives despite outstanding requests and cancels them.
		forced := reachRetroStage(retroBlock(true))
		agentCommand(forced.tester, "ticket", "transition", forced.id)
		eventuallySentRetroRequests(forced.id, 2)
		Expect(json.Unmarshal([]byte(command("ticket", "archive", forced.id, "--force", "-o", "json")), &archived)).To(Succeed())
		Expect(archived.Ticket.Status).To(Equal(api.TicketStatusArchived))
		code, output = asAgent(forced.developer, "ticket", "retro", "submit", forced.id, "-m", "Too late.")
		Expect(code).NotTo(Equal(0), output)
	})
	It("asks no one when spec.retro is absent or disabled", func() {
		for _, retro := range []string{"", retroBlock(false)} {
			rt := reachRetroStage(retro)
			agentCommand(rt.tester, "ticket", "transition", rt.id)
			Expect(getTicket(rt.id).Stage).To(HaveValue(Equal("done")))
			Consistently(func() int {
				done := getTicket(rt.id)
				Expect(done.RetroRequests).To(BeNil())
				Expect(done.Status).To(Equal(api.TicketStatusDone))
				return retroAsks(rt.developerID) + retroAsks(rt.testerID) + retroAsks(rt.reviewerID)
			}, quietWindow, 500*time.Millisecond).Should(Equal(0))
			Expect(command("ticket", "show", rt.id)).NotTo(ContainSubstring("Retros"))
			code, output := asAgent(rt.developer, "ticket", "retro", "submit", rt.id, "-m", "Nobody asked.")
			Expect(code).NotTo(Equal(0))
			Expect(output).To(ContainSubstring("403"))
			command("ticket", "archive", rt.id)
		}
	})
	mergeIntoDone := func(retro string) {
		pt := setupPRFor(5, "", retro)
		pr := startWatch(pt)
		pr.State, pr.Merged, pr.MergedBy, pr.MergeCommit = "MERGED", true, "alice", strings.Repeat("e", 40)
		pt.gh.publish()
		done := eventuallyTicket(pt.id, "done", func(t api.Ticket) bool { return t.Stage != nil && *t.Stage == "done" })
		session := done.Agent.AgentId
		if retro == "" {
			Eventually(func() string { return agentTimeline(session) }, 30*time.Second, 500*time.Millisecond).Should(ContainSubstring("The ticket is done; no further work is required"))
			Consistently(func() string { return agentTimeline(session) }, quietWindow, 500*time.Millisecond).ShouldNot(ContainSubstring("Agency retro request"))
			Expect(getTicket(pt.id).RetroRequests).To(BeNil())
			return
		}
		eventuallySentRetroRequests(pt.id, 1)
		Eventually(func() string { return agentTimeline(session) }, 30*time.Second, 500*time.Millisecond).Should(ContainSubstring("Agency retro request"))
		timeline := agentTimeline(session)
		Expect(timeline).To(And(ContainSubstring("was MERGED. Stop working on it"), ContainSubstring("PROJECT-RETRO-PROMPT"), ContainSubstring("Pull request #7: ")))
		Expect(timeline).NotTo(ContainSubstring("The ticket is done; no further work is required"))
		Expect(retroAsks(session)).To(Equal(1))
		Expect(strings.Count(timeline, "was MERGED")).To(Equal(1))
	}
	It("sends the stage agent one message when a merged pull request finishes the ticket and retros are enabled", func() {
		mergeIntoDone("  retro: {enabled: true, prompt: PROJECT-RETRO-PROMPT}\n")
	})
	It("keeps the merge notice unchanged when a merged pull request finishes the ticket and retros are off", func() {
		mergeIntoDone("")
	})
	It("delivers retro requests once across server restarts", Label("restart"), func() {
		first := reachRetroStage(retroBlock(true))
		second := reachRetroStage(retroBlock(true))
		agentCommand(first.tester, "ticket", "transition", first.id)
		// Stop the server right after the transition response: the requests are
		// durable and go out after the restart.
		Expect(agencyContainer.Stop(ctx, nil)).To(Succeed())
		Expect(agencyContainer.Start(ctx)).To(Succeed())
		eventuallySentRetroRequests(first.id, 2)
		agentCommand(second.tester, "ticket", "transition", second.id)
		eventuallySentRetroRequests(second.id, 2)
		Eventually(func() string { return agentTimeline(second.developerID) }, 30*time.Second, 500*time.Millisecond).Should(ContainSubstring("Agency retro request"))
		Expect(agencyContainer.Stop(ctx, nil)).To(Succeed())
		Expect(agencyContainer.Start(ctx)).To(Succeed())
		for _, rt := range []retroTicket{first, second} {
			Eventually(func() int { return retroAsks(rt.developerID) }, 30*time.Second, 500*time.Millisecond).Should(Equal(1))
			Eventually(func() int { return retroAsks(rt.testerID) }, 30*time.Second, 500*time.Millisecond).Should(Equal(1))
		}
		Consistently(func() int {
			total := 0
			for _, rt := range []retroTicket{first, second} {
				total += retroAsks(rt.developerID) + retroAsks(rt.testerID) + retroAsks(rt.reviewerID)
			}
			return total
		}, quietWindow, 500*time.Millisecond).Should(Equal(4))
		for _, rt := range []retroTicket{first, second} {
			eventuallySentRetroRequests(rt.id, 2)
			Expect(agentCommand(rt.developer, "ticket", "retro", "submit", rt.id, "-m", "Written after a restart.")).To(ContainSubstring("recorded"))
		}
	})
	It("keeps a ticket done when a retro request cannot be delivered, shows it and lets an admin ask again", func() {
		rt := reachRetroStage(retroBlock(true))
		// The tester's session disappears before the ticket is done.
		Expect(withPaseo(paseoEndpoint(), func(ctx context.Context, c *paseo.Client) error {
			return c.ArchiveAgent(ctx, rt.testerID)
		})).To(Succeed())
		agentCommand(rt.tester, "ticket", "transition", rt.id)
		Eventually(func() string {
			done := getTicket(rt.id)
			Expect(done.Stage).To(HaveValue(Equal("done")))
			if done.StatusReason == nil {
				return ""
			}
			return *done.StatusReason
		}, 90*time.Second, 500*time.Millisecond).Should(HavePrefix("Retro request to the tester agent failed"))
		Expect(command("ticket", "show", rt.id)).To(And(ContainSubstring("failed after 3 attempts"), ContainSubstring("agency ticket retro request "+rt.id)))
		Expect(getTicket(rt.id).Status).To(Equal(api.TicketStatusDone))
		Expect(retroAsks(rt.developerID)).To(Equal(1))
	})
	It("lets the ticket's agent record retros that the admin and lead read, and denies everyone else", func() {
		leadWorkflow(true)
		_, lead := startLead(false)
		id, worker, _ := leadTicket(lead)
		_, otherWorker, _ := leadTicket(lead)
		Expect(copyData([]byte("  \n\n"), "/tmp/blank.txt", 0644)).To(Succeed())
		Expect(copyData([]byte("Second retro from a file.\nIt has two lines.\n"), "/tmp/retro.md", 0644)).To(Succeed())

		// The worker submits with -m, --file and --file -; an empty file is refused.
		var first api.TicketRetro
		Expect(json.Unmarshal([]byte(agentCommand(worker, "ticket", "retro", "submit", id, "-m", "The design prompt does not say where docs live.", "-o", "json")), &first)).To(Succeed())
		Expect(first.Label).To(Equal("R1"))
		Expect(first.Stage).To(Equal("design"))
		Expect(first.AgentName).To(HaveValue(Equal("developer")))
		Expect(agentCommand(worker, "ticket", "retro", "submit", id, "--file", testDir+"/retro.md")).To(And(ContainSubstring("retro R2 recorded"), ContainSubstring("kind: retro")))
		code, output, err := execInContainer(ctx, container, "sh", "-c", `printf 'From stdin.' | env "$1" agency ticket retro submit "$2" --file -`, "sh", worker, id)
		Expect(err).NotTo(HaveOccurred())
		Expect(code).To(Equal(0), output)
		code, output = asAgent(worker, "ticket", "retro", "submit", id, "--file", testDir+"/blank.txt")
		Expect(code).NotTo(Equal(0), output)
		code, output = asAgent(worker, "ticket", "retro", "submit", id, "-m", "a", "--file", testDir+"/retro.md")
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("exactly one"))

		// Workers cannot read retros, and a worker of another ticket cannot write.
		code, output = asAgent(worker, "ticket", "retro", "list", id)
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("403"))
		code, output = asAgent(otherWorker, "ticket", "retro", "submit", id, "-m", "not mine")
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("403"))

		// The lead reads them oldest first but cannot write; other projects are hidden.
		var listed []api.TicketRetro
		Expect(json.Unmarshal([]byte(agentCommand(lead, "ticket", "retro", "list", id, "-o", "json")), &listed)).To(Succeed())
		Expect(listed).To(HaveLen(3))
		for i, r := range listed {
			Expect(r.Label).To(Equal(fmt.Sprintf("R%d", i+1)))
			Expect(r.Author).To(Equal(auth.Subject("project", runtimeName, "ticket", id, "agent", "developer")))
			Expect(r.AgentName).To(HaveValue(Equal("developer")))
			Expect(r.Stage).To(Equal("design"))
			if i > 0 {
				Expect(r.CreatedAt).To(BeTemporally(">=", listed[i-1].CreatedAt))
			}
		}
		Expect(listed[1].Body).To(Equal("Second retro from a file.\nIt has two lines."))
		Expect(agentCommand(lead, "ticket", "retro", "list", id)).To(And(ContainSubstring("## R1 · stage design · the developer agent"), ContainSubstring("> From stdin.")))
		code, output = asLead(lead, "ticket", "retro", "submit", id, "-m", "lead note")
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("403"))
		foreignID := createStandalone(command)
		code, output = asLead(lead, "ticket", "retro", "list", foreignID)
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("404"))

		// Retros can be written in the done stage and by the admin.
		agentCommand(worker, "ticket", "transition", id)
		agentCommand(worker, "ticket", "transition", id)
		Expect(getTicket(id).Stage).To(HaveValue(Equal("done")))
		var last api.TicketRetro
		Expect(json.Unmarshal([]byte(agentCommand(worker, "ticket", "retro", "submit", id, "-m", "Done; all fine.", "-o", "json")), &last)).To(Succeed())
		Expect(last.Stage).To(Equal("done"))
		var operator api.TicketRetro
		Expect(json.Unmarshal([]byte(command("ticket", "retro", "submit", id, "-m", "Operator view.", "-o", "json")), &operator)).To(Succeed())
		Expect(operator.Label).To(Equal("R5"))
		Expect(operator.AgentName).To(BeNil())

		// ticket show points the admin and lead to them and tells workers nothing.
		shown := getTicket(id)
		Expect(shown.RetroCount).To(HaveValue(Equal(5)))
		Expect(command("ticket", "show", id)).To(ContainSubstring("5 retros recorded. Read them with `agency ticket retro list " + id + "`."))
		Expect(agentCommand(lead, "ticket", "show", id)).To(ContainSubstring("## Retros"))
		workerView := agentCommand(worker, "ticket", "show", id, "-o", "json")
		Expect(workerView).NotTo(ContainSubstring("retro_count"))
		Expect(agentCommand(worker, "ticket", "show", id)).NotTo(ContainSubstring("Retros"))

		// Archiving keeps the retros and closes submissions; deleting removes them.
		command("ticket", "archive", id)
		Expect(json.Unmarshal([]byte(command("ticket", "retro", "list", id, "-o", "json")), &listed)).To(Succeed())
		Expect(listed).To(HaveLen(5))
		code, output = run("ticket", "retro", "submit", id, "-m", "too late")
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("409"))
		command("ticket", "delete", id)
		code, output = run("ticket", "retro", "list", id)
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("404"))
	})
	It("lists a project's retros for the admin and its lead and refuses others", func() {
		leadWorkflow(true)
		_, lead := startLead(false)
		id, worker, _ := leadTicket(lead)
		second, _, _ := leadTicket(lead)
		var first api.TicketRetro
		Expect(json.Unmarshal([]byte(agentCommand(worker, "ticket", "retro", "submit", id, "-m", "The design prompt hid where docs live.\nMore detail.", "-o", "json")), &first)).To(Succeed())
		time.Sleep(1100 * time.Millisecond)
		command("ticket", "retro", "submit", second, "-m", "Operator view of the second ticket.")
		command("ticket", "archive", second)

		var listed []api.ProjectRetro
		Expect(json.Unmarshal([]byte(command("project", "retro", "list", "runtime", "-o", "json")), &listed)).To(Succeed())
		Expect(listed).To(HaveLen(2))
		Expect(listed[0].TicketTitle).To(Equal("From the lead"))
		Expect(strconv.FormatInt(listed[0].TicketId, 10)).To(Equal(id))
		Expect(listed[0].TicketArchived).To(BeFalse())
		Expect(listed[0].AgentName).To(HaveValue(Equal("developer")))
		Expect(strconv.FormatInt(listed[1].TicketId, 10)).To(Equal(second))
		Expect(listed[1].TicketArchived).To(BeTrue())
		Expect(listed[1].AgentName).To(BeNil())
		Expect(listed[1].CreatedAt).To(BeTemporally(">=", listed[0].CreatedAt))

		var recent []api.ProjectRetro
		Expect(json.Unmarshal([]byte(command("project", "retro", "list", "runtime", "--since", listed[1].CreatedAt.Format(time.RFC3339Nano), "-o", "json")), &recent)).To(Succeed())
		Expect(recent).To(HaveLen(1))
		Expect(strconv.FormatInt(recent[0].TicketId, 10)).To(Equal(second))

		// The lead reads its own project without naming it.
		var asLeadList []api.ProjectRetro
		Expect(json.Unmarshal([]byte(agentCommand(lead, "project", "retro", "list", "-o", "json")), &asLeadList)).To(Succeed())
		Expect(asLeadList).To(HaveLen(2))
		markdown := agentCommand(lead, "project", "retro", "list")
		Expect(markdown).To(And(ContainSubstring("kind: project_retro_list"), ContainSubstring("## Ticket "+id+": From the lead"), ContainSubstring("## Ticket "+second+": From the lead (archived)"), ContainSubstring("> The design prompt hid where docs live.")))
		code, output := asLead(lead, "project", "retro", "list", "other-project")
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("404"))
		code, output = asAgent(worker, "project", "retro", "list", "runtime")
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("403"))
	})
	It("sends the running lead no retro notice unless spec.retro.notifyLead is set", func() {
		leadWorkflow(true)
		receipt, lead := startLead(false)
		id, worker, _ := leadTicket(lead)
		agentCommand(worker, "ticket", "retro", "submit", id, "-m", "RETRO-QUIET nobody tells the lead.")
		// The notice delay is one second in this stack.
		Consistently(func() string { return agentLog(receipt.AgentId) }, quietWindow, 500*time.Millisecond).ShouldNot(ContainSubstring("Agency retros:"))
		Expect(agentLog(receipt.AgentId)).To(And(ContainSubstring("when the admin asks"), Not(ContainSubstring("Agency tells you in this thread"))))
		Expect(command("project", "retro", "list", "runtime")).To(ContainSubstring("RETRO-QUIET"))
	})
	It("notifies the running lead of new retros and records retros without a lead", func() {
		leadWorkflow(true, "  retro: {notifyLead: true}\n")
		receipt, lead := startLead(false)
		id, worker, _ := leadTicket(lead)
		agentCommand(worker, "ticket", "retro", "submit", id, "-m", "RETRO-ONE the integration tests need Docker.")
		agentCommand(worker, "ticket", "retro", "submit", id, "-m", "RETRO-TWO the stage prompt omits the test command.")
		eventuallyLogs(receipt.AgentId, "Agency retros:", "RETRO-ONE the integration tests need Docker.", "RETRO-TWO the stage prompt omits the test command.", "agency ticket retro list "+id, "agency project retro list --since")

		// Without a lead, recording still works and nothing breaks.
		command("project", "lead", "stop", "runtime")
		code, output := asAgent(worker, "ticket", "retro", "submit", id, "-m", "Recorded after the lead stopped.")
		Expect(code).To(Equal(0), output)
		leadWorkflow(false)
		code, output = run("ticket", "retro", "submit", id, "-m", "Recorded in a project without a lead.")
		Expect(code).To(Equal(0), output)
		Expect(command("project", "retro", "list", "runtime")).To(ContainSubstring("4 retros on 1 ticket."))
	})
	It("lets a worker ask the lead, which answers and wakes it, and lets them exchange messages through Agency", func() {
		leadWorkflow(true)
		leadReceipt, lead := startLead(false)
		id, worker, workerAgent := leadTicket(lead)
		Expect(getTicket(id).Prompt).To(HaveValue(ContainSubstring("Ask the project lead")))
		askQuestion(worker, id, "The design says X, but module Y assumes Z. Which wins?")
		asked := getTicket(id)
		Expect(asked.Status).To(Equal(api.TicketStatusAwaitingLead))
		Expect(asked.NextAction).To(HaveValue(Equal(api.TicketNextAction("yield"))))
		Expect(asked.Question).NotTo(BeNil())
		code, output := asAgent(worker, "ticket", "transition", id)
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("409"))
		eventuallyLogs(leadReceipt.AgentId, "Agency question Q1 on ticket "+id, "> The design says X, but module Y assumes Z. Which wins?")
		var open []api.TicketQuestion
		Expect(json.Unmarshal([]byte(agentCommand(lead, "ticket", "question", "list", "--status", "open", "-o", "json")), &open)).To(Succeed())
		Expect(open).To(HaveLen(1))
		// The worker cannot answer its own question.
		code, output = asAgent(worker, "ticket", "question", "answer", id, "Q1", "-m", "mine")
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("403"))
		agentCommand(lead, "ticket", "question", "answer", id, "Q1", "-m", "Z wins; update the design accordingly.")
		eventuallyLogs(workerAgent, "answer to your question Q1", "answered by the project lead", "> Z wins; update the design accordingly.")
		Eventually(func() api.TicketStatus { return getTicket(id).Status }, 60*time.Second, 500*time.Millisecond).ShouldNot(Equal(api.TicketStatusAwaitingLead))
		agentCommand(worker, "ticket", "transition", id)
		Expect(getTicket(id).Stage).To(HaveValue(Equal("implement")))

		// Messages: lead to worker, then the worker's reply to the lead.
		agentCommand(lead, "ticket", "message", "send", id, "-m", "Also handle an empty input list.")
		eventuallyLogs(workerAgent, "message M1 from the project lead", "> Also handle an empty input list.")
		agentCommand(worker, "ticket", "message", "send", id, "-m", "This also needs a schema migration; I am including it.")
		eventuallyLogs(leadReceipt.AgentId, "message M2 from the developer agent", "> This also needs a schema migration; I am including it.")
		code, output = asAgent(worker, "ticket", "message", "send", id, "--interrupt", "-m", "stop")
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("403"))
		Eventually(func() []api.TicketMessageStatus {
			var messages []api.TicketMessage
			Expect(json.Unmarshal([]byte(agentCommand(lead, "ticket", "message", "list", id, "-o", "json")), &struct {
				Messages *[]api.TicketMessage `json:"messages"`
			}{&messages})).To(Succeed())
			var statuses []api.TicketMessageStatus
			for _, m := range messages {
				statuses = append(statuses, m.Status)
			}
			return statuses
		}, 60*time.Second, 500*time.Millisecond).Should(Equal([]api.TicketMessageStatus{api.Delivered, api.Delivered}))
		Expect(agentCommand(lead, "ticket", "message", "list", id)).To(And(ContainSubstring("Q1"), ContainSubstring("M1"), ContainSubstring("M2")))
		// Another worker's token reaches nothing here: workers have no channel between them.
		code, output = asAgent(agentEnv(id, "developer", "some-other-session"), "ticket", "message", "send", id, "-m", "hi")
		Expect(code).NotTo(Equal(0), output)
	})
	It("escalates a question to an admin who answers it, and tells the lead", func() {
		leadWorkflow(true)
		leadReceipt, lead := startLead(false)
		id, worker, workerAgent := leadTicket(lead)
		askQuestion(worker, id, "Should this change the public API?")
		eventuallyLogs(leadReceipt.AgentId, "Agency question Q1 on ticket "+id)
		agentCommand(lead, "ticket", "question", "escalate", id, "Q1", "-m", "This changes the public API; needs your call.")
		escalated := getTicket(id)
		Expect(escalated.Status).To(Equal(api.TicketStatusAwaitingInput))
		Expect(escalated.StatusReason).To(HaveValue(ContainSubstring("Q1 escalated by the lead: This changes the public API; needs your call.")))
		code, output := asLead(lead, "ticket", "question", "answer", id, "Q1", "-m", "I decide")
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("409"))
		command("ticket", "question", "answer", id, "Q1", "-m", "Yes, version the API.")
		eventuallyLogs(workerAgent, "answered by an admin", "> Yes, version the API.")
		eventuallyLogs(leadReceipt.AgentId, "an admin answered question Q1", "Yes, version the API.")
	})
	It("redelivers an open question to the next lead after a replacement", func() {
		leadWorkflow(true)
		first, firstEnv := startLead(false)
		id, worker, workerAgent := leadTicket(firstEnv)
		askQuestion(worker, id, "Which wins?")
		eventuallyLogs(first.AgentId, "Agency question Q1 on ticket "+id)
		second, secondEnv := startLead(true)
		eventuallyLogs(second.AgentId, "Agency question Q1 on ticket "+id)
		code, output := asLead(firstEnv, "ticket", "question", "answer", id, "Q1", "-m", "from the old lead")
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("401"))
		agentCommand(secondEnv, "ticket", "question", "answer", id, "Q1", "-m", "From the new lead.")
		eventuallyLogs(workerAgent, "> From the new lead.")
		// Stopping the lead leaves a later question to the admin.
		agentCommand(worker, "ticket", "transition", id)
		command("project", "lead", "stop", "runtime")
		askQuestion(worker, id, "Anyone there?")
		asked := getTicket(id)
		Expect(asked.Status).To(Equal(api.TicketStatusAwaitingInput))
		Expect(asked.StatusReason).To(HaveValue(ContainSubstring("(no project lead is running)")))
	})
	It("keeps questions and answers across a server restart", Label("restart"), func() {
		leadWorkflow(true)
		leadReceipt, lead := startLead(false)
		id, worker, workerAgent := leadTicket(lead)
		askQuestion(worker, id, "Survive a restart?")
		Expect(agencyContainer.Stop(ctx, nil)).To(Succeed())
		Expect(agencyContainer.Start(ctx)).To(Succeed())
		// The lead session and its credential live in the database.
		code, output := asLead(lead, "ticket", "question", "list", "-o", "json")
		Expect(code).To(Equal(0), output)
		eventuallyLogs(leadReceipt.AgentId, "Agency question Q1 on ticket "+id)
		Expect(getTicket(id).Question).NotTo(BeNil())
		agentCommand(lead, "ticket", "question", "answer", id, "Q1", "-m", "Yes, deliveries are durable.")
		Expect(agencyContainer.Stop(ctx, nil)).To(Succeed())
		Expect(agencyContainer.Start(ctx)).To(Succeed())
		eventuallyLogs(workerAgent, "> Yes, deliveries are durable.")
		Eventually(func() api.TicketStatus { return getTicket(id).Status }, 60*time.Second, 500*time.Millisecond).ShouldNot(Equal(api.TicketStatusAwaitingLead))
	})
	It("sends questions to the admin and keeps worker messages on the ticket in a project without spec.lead", func() {
		leadWorkflow(false)
		code, output := run("project", "lead", "start", "runtime")
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("400"))
		var created api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "create", "--project", "runtime", "--workflow", "feature", "--title", "No lead here", "-o", "json")), &created)).To(Succeed())
		id := strconv.FormatInt(created.Id, 10)
		var receipt api.LaunchDispatchReceipt
		Expect(json.Unmarshal([]byte(command("ticket", "dispatch", id, "-o", "json")), &receipt)).To(Succeed())
		worker := agentEnv(id, "developer", receipt.DispatchId)
		current := getTicket(id)
		Expect(*current.Prompt).To(ContainSubstring("Ask the admin"))
		Expect(strings.ToLower(*current.Prompt)).NotTo(ContainSubstring("lead"))
		askQuestion(worker, id, "Which wins, the design or module Y?")
		asked := getTicket(id)
		Expect(asked.Status).To(Equal(api.TicketStatusAwaitingInput))
		Expect(asked.StatusReason).To(HaveValue(Equal("Q1: the developer agent asks: Which wins, the design or module Y?")))
		var questions []api.TicketQuestion
		Expect(json.Unmarshal([]byte(command("ticket", "question", "list", "--status", "escalated", "-o", "json")), &questions)).To(Succeed())
		Expect(questions).NotTo(BeEmpty())
		command("ticket", "question", "answer", id, "Q1", "-m", "The design.")
		eventuallyLogs(receipt.AgentId, "answered by an admin", "> The design.")
		var message api.TicketMessage
		Expect(json.Unmarshal([]byte(agentCommand(worker, "ticket", "message", "send", id, "-m", "The scope is larger than the ticket says.", "-o", "json")), &message)).To(Succeed())
		Expect(message.Status).To(Equal(api.Unrouted))
		Expect(command("ticket", "message", "list", id)).To(ContainSubstring("The scope is larger"))
	})
	It("escalates questions to the admin when spec.lead is configured but no lead is running", func() {
		leadWorkflow(true)
		var created api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "create", "--project", "runtime", "--workflow", "feature", "--title", "Lead not started", "-o", "json")), &created)).To(Succeed())
		id := strconv.FormatInt(created.Id, 10)
		var receipt api.LaunchDispatchReceipt
		Expect(json.Unmarshal([]byte(command("ticket", "dispatch", id, "-o", "json")), &receipt)).To(Succeed())
		worker := agentEnv(id, "developer", receipt.DispatchId)
		Expect(*getTicket(id).Prompt).To(ContainSubstring("Ask the project lead"))
		askQuestion(worker, id, "Anyone there?")
		asked := getTicket(id)
		Expect(asked.Status).To(Equal(api.TicketStatusAwaitingInput))
		Expect(asked.StatusReason).To(HaveValue(Equal("Q1: the developer agent asks: Anyone there? (no project lead is running)")))
		var message api.TicketMessage
		Expect(json.Unmarshal([]byte(agentCommand(worker, "ticket", "message", "send", id, "-m", "FYI", "-o", "json")), &message)).To(Succeed())
		Expect(message.Status).To(Equal(api.Unrouted))
		command("ticket", "question", "answer", id, "Q1", "-m", "Go on.")
		eventuallyLogs(receipt.AgentId, "> Go on.")
	})

	// ---- ticket trace ----
	traceOf := func(id string, args ...string) api.TicketTrace {
		var trace api.TicketTrace
		Expect(json.Unmarshal([]byte(command(append([]string{"ticket", "trace", id, "-o", "json"}, args...)...)), &trace)).To(Succeed())
		return trace
	}
	spansNamed := func(trace api.TicketTrace, name string) []api.TraceSpan {
		var out []api.TraceSpan
		for _, s := range trace.Spans {
			if s.Name == name {
				out = append(out, s)
			}
		}
		return out
	}
	traceAttr := func(s api.TraceSpan, key string) any {
		for _, a := range s.Attributes {
			if a.Key == key {
				return a.Value
			}
		}
		return nil
	}
	spanByID := func(trace api.TicketTrace, id string) *api.TraceSpan {
		for i := range trace.Spans {
			if trace.Spans[i].SpanId == id {
				return &trace.Spans[i]
			}
		}
		return nil
	}
	// isDescendant reports whether span lies below ancestor in the tree.
	isDescendant := func(trace api.TicketTrace, span, ancestor api.TraceSpan) bool {
		for cur := &span; cur != nil && cur.ParentSpanId != nil; {
			if *cur.ParentSpanId == ancestor.SpanId {
				return true
			}
			cur = spanByID(trace, *cur.ParentSpanId)
		}
		return false
	}
	checkWorkflow := func(check string) string {
		fixture, err := os.ReadFile("testdata/runtime.yaml")
		Expect(err).NotTo(HaveOccurred())
		workflow := strings.ReplaceAll(string(fixture), "PROJECT_KEY", projectKey)
		return strings.Replace(workflow, "          prompt: Implement the change.\n", "          prompt: Implement the change.\n          verification:\n            execution: worker-workspace\n            checks:\n              - name: tests\n                kind: command\n                command: {run: '"+check+"', timeout: 60s}\n", 1)
	}
	workspaceDir := func(id string) string {
		workspace := getTicket(id).Agent.WorkspaceId
		Expect(workspace).NotTo(BeNil())
		for _, w := range activeWorkspaces(false) {
			if w.ID == *workspace {
				return w.Cwd
			}
		}
		Fail("the ticket's workspace is not active")
		return ""
	}
	// remoteAhead gives the project checkout an origin whose main is one commit
	// ahead of the checkout's stale local main, and leaves work in progress in
	// the checkout. It returns the commit on origin/main.
	remoteAhead := func() string {
		script := `set -eu; p="$1/project"; git init -q --bare -b main "$1/origin.git"; git -C "$p" remote add origin "$1/origin.git"; git -C "$p" push -q origin main
git clone -q "$1/origin.git" "$1/other"; printf 'landed\n' > "$1/other/landed.txt"; git -C "$1/other" add landed.txt
git -C "$1/other" -c user.name=Agency-Test -c user.email=agency-test@example.invalid commit -qm landed; git -C "$1/other" push -q origin main; git -C "$1/other" rev-parse HEAD
printf 'work in progress\n' > "$p/wip.txt"; printf 'edited\n' >> "$p/README.md"`
		return strings.TrimSpace(runtimeCommand("sh", "-c", script, "sh", testDir))
	}
	checkoutState := func() string {
		return runtimeCommand("sh", "-c", `cd "$1/project" && git rev-parse HEAD main && git status --porcelain && git symbolic-ref HEAD && git stash list && git diff`, "sh", testDir)
	}
	It("branches a dispatched worktree from the fetched remote base and reviews against it", func() {
		ahead := remoteAhead()
		before := checkoutState()
		rt := setupReview(1)
		Expect(strings.TrimSpace(runtimeCommand("git", "-C", rt.dir, "rev-parse", "HEAD"))).To(Equal(ahead), "the worktree must start at origin/main, not the stale local main")
		Expect(checkoutState()).To(Equal(before), "dispatch changed the main checkout")
		own := commitWork(rt, "design.md", "# Design")
		failure := requestTransition(rt.developer, rt.id)
		Expect(failure.Verification.Status).To(Equal("waiting_for_review"))
		turn := waitForTurn(rt.id, "reviewer", "review_request")
		reviewer := agentEnv(rt.id, "reviewer", turn.Handoff.Id)
		round := showReview(reviewer, rt.id)
		Expect(round.BaseCommit).To(Equal(ahead), "the review must compare with the commit the worktree started from")
		Expect(round.HeadCommit).To(Equal(own))
		Expect(strings.Fields(runtimeCommand("git", "-C", rt.dir, "diff", "--name-only", round.BaseCommit, round.HeadCommit))).To(Equal([]string{"design.md"}))
		trace := traceOf(rt.id)
		Expect(spansNamed(trace, "paseo.git.fetch")).To(HaveLen(1))
		resolved := spansNamed(trace, "paseo.git.resolve_base")
		Expect(resolved).To(HaveLen(1))
		Expect(traceAttr(resolved[0], "agency.git.base.commit")).To(Equal(ahead))
		Expect(traceAttr(resolved[0], "agency.git.base.ref")).To(Equal("origin/main"))
	})
	It("dispatches from a commit, a tag, an explicit remote ref and a local-only branch, and warns when the fetch fails", func() {
		ahead := remoteAhead()
		stale := strings.TrimSpace(runtimeCommand("git", "-C", testDir+"/project", "rev-parse", "main"))
		runtimeCommand("sh", "-c", `cd "$1/project" && git tag v1 && git branch local-only`, "sh", testDir)
		fixture, err := os.ReadFile("testdata/runtime.yaml")
		Expect(err).NotTo(HaveOccurred())
		Expect(copyData([]byte(strings.ReplaceAll(string(fixture), "PROJECT_KEY", projectKey)), "/test/runtime.yaml", 0644)).To(Succeed())
		command("apply", "-f", "/test/runtime.yaml")
		dispatch := func(base string) api.LaunchDispatchReceipt {
			var ticket api.Ticket
			Expect(json.Unmarshal([]byte(command("ticket", "create", "--project", "runtime", "--workflow", "feature", "--title", "Base "+base, "-o", "json")), &ticket)).To(Succeed())
			var receipt api.LaunchDispatchReceipt
			Expect(json.Unmarshal([]byte(command("ticket", "dispatch", strconv.FormatInt(ticket.Id, 10), "--base", base, "-o", "json")), &receipt)).To(Succeed())
			Expect(strings.TrimSpace(runtimeCommand("git", "-C", receipt.Workspace.Directory, "rev-parse", "HEAD"))).To(Equal(receipt.Base.Commit))
			return receipt
		}
		for _, c := range []struct{ base, commit string }{{stale, stale}, {"v1", stale}, {"origin/main", ahead}, {"local-only", stale}, {"main", ahead}} {
			receipt := dispatch(c.base)
			Expect(receipt.Base.Commit).To(Equal(c.commit), "base %s", c.base)
			Expect(receipt.Base.Warning).To(BeEmpty(), "base %s", c.base)
		}
		// An unreachable origin falls back to the local ref with a warning.
		runtimeCommand("git", "-C", testDir+"/project", "remote", "set-url", "origin", testDir+"/missing.git")
		receipt := dispatch("main")
		Expect(receipt.Base.Commit).To(Equal(stale))
		Expect(receipt.Base.Warning).To(ContainSubstring("could not fetch origin"))
		Expect(receipt.Base.Ref).To(Equal("main"))
	})
	It("does not trace a transition handed to review or a refused transition as an error", func() {
		rt := setupReview(1)
		id := rt.id
		commitWork(rt, "design.md", "# Design")
		Expect(requestTransition(rt.developer, id).Verification.Status).To(Equal("waiting_for_review"))
		turn := waitForTurn(id, "reviewer", "review_request")
		// The reviewer holds the turn, so a transition from it is refused with 409.
		code, output := asAgent(agentEnv(id, "reviewer", turn.Handoff.Id), "ticket", "transition", id)
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("409"))

		trace := traceOf(id)
		DeferCleanup(func() {
			if CurrentSpecReport().Failed() {
				fmt.Fprintf(GinkgoWriter, "TICKET TRACE:\n%s\n", command("ticket", "trace", id, "--all"))
			}
		})
		var statuses []any
		for _, s := range spansNamed(trace, "POST /api/v1/tickets/{id}/transitions") {
			statuses = append(statuses, traceAttr(s, "http.response.status_code"))
			Expect(s.Status).NotTo(Equal(api.TraceSpanStatus("error")), "%v", traceAttr(s, "agency.response.message"))
			if code, _ := traceAttr(s, "http.response.status_code").(float64); code >= 400 {
				Expect(traceAttr(s, "agency.response.message")).NotTo(BeNil())
			}
		}
		Expect(statuses).To(ContainElements(BeNumerically("==", 422), BeNumerically("==", 409)))
		var outcomes []any
		for _, s := range spansNamed(trace, "ticket.transition") {
			outcomes = append(outcomes, traceAttr(s, "agency.transition.outcome"))
		}
		Expect(outcomes).To(ContainElements("waiting_for_review", "refused"))
		for _, s := range trace.Spans {
			if s.Status == api.TraceSpanStatus("error") {
				msg := ""
				if s.StatusMessage != nil {
					msg = *s.StatusMessage
				}
				Fail(fmt.Sprintf("span %s ended with status error: %s", s.Name, msg))
			}
		}
		Expect(command("ticket", "trace", id, "--errors")).NotTo(ContainSubstring("transitions"))
	})
	It("traces a ticket from creation through dispatch, a check, a question and the archive", func() {
		Expect(copyData([]byte(checkWorkflow("test -f check-pass")), "/test/runtime.yaml", 0644)).To(Succeed())
		command("apply", "-f", "/test/runtime.yaml")
		var ticket api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "create", "--project", "runtime", "--workflow", "feature", "--title", "Traced", "-o", "json")), &ticket)).To(Succeed())
		id := strconv.FormatInt(ticket.Id, 10)
		var receipt api.LaunchDispatchReceipt
		Expect(json.Unmarshal([]byte(command("ticket", "dispatch", id, "-o", "json")), &receipt)).To(Succeed())
		worker := agentEnv(id, "developer", receipt.DispatchId)
		command("ticket", "transition", id)
		askQuestion(worker, id, "Which wins?")
		command("ticket", "question", "answer", id, "Q1", "-m", "The design.")
		Eventually(func() string { return agentTimeline(receipt.AgentId) }, 60*time.Second, 500*time.Millisecond).Should(ContainSubstring("answered by an admin"))
		code, _ := run("ticket", "transition", id)
		Expect(code).NotTo(Equal(0), "the check must fail until check-pass exists")
		runtimeCommand("touch", workspaceDir(id)+"/check-pass")
		command("ticket", "transition", id)
		Eventually(func() bool { t := getTicket(id); return t.Handoff != nil && t.Handoff.Status == "sent" }, 60*time.Second, 200*time.Millisecond).Should(BeTrue())
		command("ticket", "archive", id)

		trace := traceOf(id)
		DeferCleanup(func() {
			if CurrentSpecReport().Failed() {
				fmt.Fprintf(GinkgoWriter, "TICKET TRACE:\n%s\n", command("ticket", "trace", id, "--all"))
			}
		})
		// Every ended span has a duration, and the roots follow each other in start order.
		var lastRoot time.Time
		for _, s := range trace.Spans {
			if s.EndTime != nil {
				Expect(s.EndTime.Before(s.StartTime)).To(BeFalse(), s.Name)
			}
			if s.ParentSpanId == nil || spanByID(trace, *s.ParentSpanId) == nil {
				Expect(s.StartTime.Before(lastRoot)).To(BeFalse(), "roots are in start order")
				lastRoot = s.StartTime
			}
		}
		// API mutations carry their actor.
		create := spansNamed(trace, "POST /api/v1/tickets")
		Expect(create).To(HaveLen(1))
		Expect(traceAttr(create[0], "agency.actor")).To(HavePrefix("admin/"))
		Expect(traceAttr(create[0], "agency.actor.role")).To(Equal("admin"))
		Expect(traceAttr(create[0], "http.response.status_code")).To(BeNumerically("==", 201))
		Expect(spansNamed(trace, "ticket.create")).To(HaveLen(1))
		Expect(isDescendant(trace, spansNamed(trace, "ticket.create")[0], create[0])).To(BeTrue())
		// Dispatch with each Paseo call underneath, carrying the Paseo IDs.
		dispatch := spansNamed(trace, "dispatch")
		Expect(dispatch).To(HaveLen(1))
		Expect(traceAttr(dispatch[0], "agency.paseo.agent.id")).To(Equal(receipt.AgentId))
		for _, name := range []string{"paseo.workspace.create", "paseo.agent.create", "paseo.agent.message"} {
			spans := spansNamed(trace, name)
			Expect(spans).NotTo(BeEmpty(), name)
			Expect(isDescendant(trace, spans[0], dispatch[0])).To(BeTrue(), name)
			Expect(traceAttr(spans[0], "agency.paseo.host.id")).NotTo(BeNil(), name)
		}
		agentCreate := spansNamed(trace, "paseo.agent.create")[0]
		Expect(traceAttr(agentCreate, "agency.paseo.workspace.id")).To(Equal(*getTicket(id).Agent.WorkspaceId))
		Expect(traceAttr(agentCreate, "agency.paseo.agent.id")).To(Equal(receipt.AgentId))
		Expect(spansNamed(trace, "ticket.claim")).NotTo(BeEmpty())
		// The failed and the passing attempt, each with its check.
		attempts := spansNamed(trace, "transition.attempt")
		Expect(len(attempts)).To(BeNumerically(">=", 2))
		var failedAttempt, passedAttempt *api.TraceSpan
		for i := range attempts {
			switch traceAttr(attempts[i], "agency.attempt.status") {
			case "failed":
				failedAttempt = &attempts[i]
			case "passed":
				passedAttempt = &attempts[i]
			}
		}
		Expect(failedAttempt).NotTo(BeNil())
		Expect(failedAttempt.Status).To(Equal(api.TraceSpanStatus("error")))
		Expect(passedAttempt).NotTo(BeNil())
		Expect(passedAttempt.Status).To(Equal(api.TraceSpanStatus("ok")))
		var failedCheck, passedCheck *api.TraceSpan
		for _, c := range spansNamed(trace, "transition.check") {
			c := c
			if isDescendant(trace, c, *failedAttempt) {
				failedCheck = &c
			}
			if isDescendant(trace, c, *passedAttempt) {
				passedCheck = &c
			}
		}
		Expect(failedCheck).NotTo(BeNil())
		Expect(failedCheck.Status).To(Equal(api.TraceSpanStatus("error")))
		Expect(traceAttr(*failedCheck, "process.command_line")).To(Equal("test -f check-pass"))
		Expect(traceAttr(*failedCheck, "process.exit.code")).To(BeNumerically("==", 1))
		Expect(passedCheck).NotTo(BeNil())
		Expect(passedCheck.Status).To(Equal(api.TraceSpanStatus("ok")))
		Expect(traceAttr(*passedCheck, "process.exit.code")).To(BeNumerically("==", 0))
		Expect(traceAttr(*passedCheck, "agency.paseo.agent.id")).To(Equal(receipt.AgentId))
		// The handoff to the tester and its delivery under it.
		queue := spansNamed(trace, "handoff.queue")
		Expect(queue).NotTo(BeEmpty())
		deliveries := spansNamed(trace, "handoff.deliver")
		Expect(deliveries).NotTo(BeEmpty())
		var stageQueue *api.TraceSpan
		for i := range queue {
			if isDescendant(trace, queue[i], *passedAttempt) {
				stageQueue = &queue[i]
			}
		}
		Expect(stageQueue).NotTo(BeNil(), "the handoff to the tester is queued under the passing attempt")
		var delivered bool
		for _, d := range deliveries {
			if d.ParentSpanId != nil && *d.ParentSpanId == stageQueue.SpanId && traceAttr(d, "agency.delivery.outcome") == "sent" {
				delivered = true
				Expect(traceAttr(d, "agency.paseo.agent.id")).NotTo(BeNil())
			}
		}
		Expect(delivered).To(BeTrue())
		// The question and its answer, with the answer's delivery to the worker.
		ask, answer := spansNamed(trace, "question.ask"), spansNamed(trace, "question.answer")
		Expect(ask).To(HaveLen(1))
		Expect(answer).To(HaveLen(1))
		Expect(traceAttr(ask[0], "agency.actor")).To(ContainSubstring("agent/developer"))
		Expect(traceAttr(answer[0], "agency.actor")).To(HavePrefix("admin/"))
		answerQueue := spansNamed(trace, "handoff.queue")
		var answerDelivered bool
		for _, q := range answerQueue {
			if isDescendant(trace, q, answer[0]) {
				for _, d := range deliveries {
					if d.ParentSpanId != nil && *d.ParentSpanId == q.SpanId {
						answerDelivered = true
					}
				}
			}
		}
		Expect(answerDelivered).To(BeTrue(), "the answer's delivery continues the answer's trace")
		// One trace per ticket from dispatch: the root, its stages and the agent's
		// turn. The question is under the agent's turn, the admin's answer under
		// the stage, and agent state changes are events on turns, not spans.
		roots := spansNamed(trace, "ticket")
		Expect(roots).To(HaveLen(1))
		Expect(roots[0].ParentSpanId).To(BeNil())
		Expect(roots[0].TraceId).To(Equal(dispatch[0].TraceId))
		Expect(roots[0].TraceId).NotTo(Equal(create[0].TraceId), "the create request is an earlier trace of its own")
		Expect(traceAttr(roots[0], "agency.ticket.end_reason")).To(Equal("archived"), "archiving ends the root")
		Expect(roots[0].EndTime).NotTo(BeNil())
		for _, name := range []string{"ticket.stage", "agent.turn"} {
			for _, s := range spansNamed(trace, name) {
				Expect(s.EndTime).NotTo(BeNil(), name+" must end with the archive")
			}
		}
		turns := spansNamed(trace, "agent.turn")
		Expect(turns).NotTo(BeEmpty())
		Expect(traceAttr(turns[0], "agency.agent.name")).To(Equal("developer"))
		Expect(traceAttr(turns[0], "agency.paseo.agent.id")).To(Equal(receipt.AgentId))
		Expect(traceAttr(turns[0], "agency.turn.start_reason")).To(Equal("dispatch"))
		var asked api.TraceSpan
		for _, s := range trace.Spans {
			if s.ParentSpanId != nil && traceAttr(s, "agency.operation") == "askQuestion" {
				asked = s
			}
		}
		Expect(asked.SpanId).NotTo(BeEmpty())
		Expect(spanByID(trace, *asked.ParentSpanId).Name).To(Equal("agent.turn"), "the agent's request is under its turn")
		// The question's turn is a turn of the developer in the stage it asked in.
		Expect(isDescendant(trace, ask[0], asked)).To(BeTrue())
		answered := spansNamed(trace, "POST /api/v1/tickets/{id}/questions/{number}/answer")
		Expect(answered).To(HaveLen(1))
		Expect(spanByID(trace, *answered[0].ParentSpanId).Name).To(Equal("ticket.stage"), "the admin's answer is under the stage")
		Expect(spansNamed(trace, "agent.state")).To(BeEmpty(), "agent state changes are events on turns")
		var stateEvents int
		for _, turn := range turns {
			if turn.Events != nil {
				for _, e := range *turn.Events {
					if e.Name == "agent.state" {
						stateEvents++
					}
				}
			}
		}
		Expect(stateEvents).To(BeNumerically(">", 0))
		archive := spansNamed(trace, "ticket.archive")
		Expect(archive).To(HaveLen(1))
		workspaceArchive := spansNamed(trace, "paseo.workspace.archive")
		Expect(workspaceArchive).NotTo(BeEmpty())
		Expect(isDescendant(trace, workspaceArchive[0], archive[0])).To(BeTrue())
		// Failed spans carry their message, and the markdown shows the tree.
		Expect(failedCheck.StatusMessage).To(HaveValue(ContainSubstring("exit code 1")))
		text := command("ticket", "trace", id)
		Expect(text).To(And(ContainSubstring("kind: ticket_trace"), ContainSubstring("└─ ticket.create"), ContainSubstring("ticket · #"+id), ContainSubstring("ticket.stage · stage=backlog"), ContainSubstring("agent.turn · agent=developer start=dispatch"), ContainSubstring("transition.check · check=tests"), ContainSubstring("✗ check \"tests\" failed: exit code 1")))
		Expect(command("ticket", "trace", id, "--errors")).To(And(ContainSubstring("transition.check"), ContainSubstring("ticket.stage"), Not(ContainSubstring("ticket.create"))))
	})
	It("traces a failed handoff delivery with its retry", Label("paseo-proxy"), func() {
		id := createRuntimeTicket("Retried handoff")
		proxyMode("pass")
		var receipt api.LaunchDispatchReceipt
		Expect(json.Unmarshal([]byte(command("ticket", "dispatch", id, "-o", "json")), &receipt)).To(Succeed())
		command("ticket", "transition", id)
		// Paseo becomes unreachable while the handoff to the tester is delivered.
		proxyMode("drop-down")
		command("ticket", "transition", id)
		Eventually(func() int {
			count := 0
			for _, s := range spansNamed(traceOf(id), "handoff.deliver") {
				if s.Status == api.TraceSpanStatus("error") {
					count++
				}
			}
			return count
		}, 60*time.Second, 500*time.Millisecond).Should(BeNumerically(">=", 1))
		proxyMode("pass")
		Eventually(func() bool { t := getTicket(id); return t.Handoff != nil && t.Handoff.Status == "sent" }, 90*time.Second, 500*time.Millisecond).Should(BeTrue())
		trace := traceOf(id)
		deliveries := spansNamed(trace, "handoff.deliver")
		Expect(len(deliveries)).To(BeNumerically(">=", 2))
		var failed, sent *api.TraceSpan
		for i := range deliveries {
			switch {
			case deliveries[i].Status == api.TraceSpanStatus("error") && failed == nil:
				failed = &deliveries[i]
			case traceAttr(deliveries[i], "agency.delivery.outcome") == "sent":
				sent = &deliveries[i]
			}
		}
		Expect(failed).NotTo(BeNil())
		Expect(failed.StatusMessage).To(HaveValue(Not(BeEmpty())))
		Expect(traceAttr(*failed, "agency.delivery.outcome")).To(Equal("retry"))
		Expect(traceAttr(*failed, "agency.delivery.backoff_ms")).NotTo(BeNil())
		Expect(sent).NotTo(BeNil())
		Expect(sent.TraceId).To(Equal(failed.TraceId), "retries continue the queuing trace")
		Expect(sent.ParentSpanId).To(Equal(failed.ParentSpanId))
		Expect(sent.StartTime.After(failed.StartTime)).To(BeTrue())
	})
	It("traces a failed GitHub poll", func() {
		pt := setupPR(5)
		id := pt.id
		startWatch(pt)
		// The PR disappears from GitHub: every poll now fails.
		delete(pt.gh.prs, 7)
		pt.gh.publish()
		var failed api.TraceSpan
		Eventually(func() bool {
			for _, s := range spansNamed(traceOf(id), "pull_request.poll") {
				if s.Status == api.TraceSpanStatus("error") {
					failed = s
					return true
				}
			}
			return false
		}, 60*time.Second, 500*time.Millisecond).Should(BeTrue())
		Expect(failed.StatusMessage).To(HaveValue(ContainSubstring("Could not resolve to a PullRequest")))
		Expect(traceAttr(failed, "error.type")).To(Equal("not_found"))
		Expect(traceAttr(failed, "agency.pull_request.poll_failures")).To(BeNumerically(">=", 1))
		Expect(traceAttr(failed, "agency.pull_request.next_poll_at")).NotTo(BeNil())
		Expect(traceAttr(failed, "server.address")).To(Equal("api.github.com"))
		Expect(failed.ParentSpanId).NotTo(BeNil())
		Expect(spanByID(traceOf(id), *failed.ParentSpanId).Name).To(Equal("ticket.wait"), "a failed poll is under the wait: the agent yielded to the PR's human review")
		// Polls that succeeded before the failure are folded in the Markdown output.
		Expect(command("ticket", "trace", id, "--errors")).To(ContainSubstring("pull_request.poll"))
	})
	// turnOf is the agent.turn that a span lies under, if any.
	turnOf := func(trace api.TicketTrace, span api.TraceSpan) *api.TraceSpan {
		for cur := &span; cur != nil && cur.ParentSpanId != nil; {
			cur = spanByID(trace, *cur.ParentSpanId)
			if cur != nil && cur.Name == "agent.turn" {
				return cur
			}
		}
		return nil
	}
	parentOf := func(trace api.TicketTrace, span api.TraceSpan) *api.TraceSpan {
		if span.ParentSpanId == nil {
			return nil
		}
		return spanByID(trace, *span.ParentSpanId)
	}
	// requestOf finds the request spans with an API operation, in start order.
	requestsOf := func(trace api.TicketTrace, operation string) []api.TraceSpan {
		var out []api.TraceSpan
		for _, s := range trace.Spans {
			if traceAttr(s, "agency.operation") == operation {
				out = append(out, s)
			}
		}
		return out
	}
	It("traces a ticket as one hierarchy from dispatch to done: stages, agent turns and their operations", func() {
		suffix := strings.TrimPrefix(runtimeName, "runtime-")
		repoName := "pr-" + suffix
		workflow := fmt.Sprintf(`apiVersion: agency/v1
kind: Project
metadata:
  project: runtime
spec:
  repository: github.com/example/%s
  agentRuntime: {type: paseo, paseo: {projectKey: %s}}
  agents:
    - name: developer
      provider: {kind: mock, mock: {model: e2e-fast-stream, mode: load-test}}
      prompt: Developer standing instructions.
    - name: reviewer
      provider: {kind: mock, mock: {model: e2e-fast-stream, mode: load-test}}
      prompt: Reviewer standing instructions.
  workflows:
    feature:
      stages:
        - name: implement
          agent: developer
          prompt: Implement the change.
          verification:
            execution: worker-workspace
            checks:
              - name: count
                kind: command
                command: {run: 'true', timeout: 20s}
            review:
              maxRounds: 3
              reviewers:
                - name: change-review
                  agent: reviewer
                  prompt: REVIEW-INSTRUCTIONS check the change.
        - name: pull-request
          agent: developer
          prompt: PR-STAGE-PROMPT open the pull request.
          pullRequest: {maxRounds: 5}
`, repoName, projectKey)
		Expect(copyData([]byte(workflow), "/test/runtime.yaml", 0644)).To(Succeed())
		command("apply", "-f", "/test/runtime.yaml")
		var ticket api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "create", "--project", "runtime", "--workflow", "feature", "--title", "One hierarchy", "-o", "json")), &ticket)).To(Succeed())
		id := strconv.FormatInt(ticket.Id, 10)
		var receipt api.LaunchDispatchReceipt
		Expect(json.Unmarshal([]byte(command("ticket", "dispatch", id, "-o", "json")), &receipt)).To(Succeed())
		DeferCleanup(func() {
			if CurrentSpecReport().Failed() {
				fmt.Fprintf(GinkgoWriter, "TICKET TRACE:\n%s\n", command("ticket", "trace", id, "--all"))
			}
		})
		origin := testDir + "/origin.git"
		runtimeCommand("git", "init", "-q", "--bare", origin)
		runtimeCommand("git", "-C", receipt.Workspace.Directory, "remote", "add", "origin", origin)
		pt := &prTicket{reviewTicket: reviewTicket{id: id, dir: receipt.Workspace.Directory, dispatch: receipt.DispatchId, developer: agentEnv(id, "developer", receipt.DispatchId)},
			repoName: repoName, origin: origin, branch: strings.TrimSpace(runtimeCommand("git", "-C", receipt.Workspace.Directory, "rev-parse", "--abbrev-ref", "HEAD"))}
		pt.gh = &fakeGitHub{ctx: ctx, agency: agencyContainer, owner: "example", name: repoName, prs: map[int]*ghPR{}}
		code, output, err := execInContainer(ctx, agencyContainer, "mkdir", "-p", "/tmp/fake-gh")
		Expect(err).NotTo(HaveOccurred())
		Expect(code).To(Equal(0), output)
		pt.gh.publish()
		// The dispatch moves the ticket into the first stage; the developer works there.
		Expect(getTicket(id).Stage).To(HaveValue(Equal("implement")))

		// Review loop: a failing finding, a fix, an approval.
		commitWork(pt.reviewTicket, "change.md", "# Change")
		Expect(requestTransition(pt.developer, id).Verification.Status).To(Equal("waiting_for_review"))
		reviewer := agentEnv(id, "reviewer", waitForTurn(id, "reviewer", "review_request").Handoff.Id)
		addFinding(reviewer, id, "blocking", "change.md", "Missing section")
		agentCommand(reviewer, "ticket", "review", "submit", id, "-m", "One blocker")
		waitForTurn(id, "developer", "review_response")
		agentCommand(pt.developer, "ticket", "review", "reply", id, "F1", "--fixed", "-m", "Added it")
		commitWork(pt.reviewTicket, "change.md", "## Section")
		Expect(requestTransition(pt.developer, id).Verification.Status).To(Equal("waiting_for_review"))
		// The reviewer's session keeps its original token for the second round.
		waitForTurn(id, "reviewer", "review_request")
		agentCommand(reviewer, "ticket", "review", "reply", id, "F1", "--resolve")
		agentCommand(reviewer, "ticket", "review", "submit", id)
		waitForTurn(id, "developer", "review_result")
		Expect(agentCommand(pt.developer, "ticket", "transition", id, "-o", "json")).To(ContainSubstring(`"stage":"pull-request"`))

		// The agent asks a question in the pull-request stage and the admin answers.
		askQuestion(pt.developer, id, "Which base?")
		command("ticket", "question", "answer", id, "Q1", "-m", "Main.")
		Eventually(func() string { return agentTimeline(receipt.AgentId) }, 60*time.Second, 500*time.Millisecond).Should(ContainSubstring("answered by an admin"))

		// CI fails once, the agent fixes it, then the PR is merged.
		pr := startWatch(pt)
		pr.Checks = []ghCheck{{Name: "unit", Status: "COMPLETED", Conclusion: "FAILURE", Run: 101}}
		pt.gh.publish()
		waitForRound(id, 1)
		head := pushWork(pt, "change.md", "fix CI")
		pr.Head, pr.Checks = head, []ghCheck{{Name: "unit", Status: "COMPLETED", Conclusion: "SUCCESS", Run: 102}}
		pt.gh.publish()
		Expect(requestTransition(pt.developer, id).Verification.Status).To(Equal("waiting_for_pull_request"))
		pr.State, pr.Merged, pr.MergedBy, pr.MergeCommit = "MERGED", true, "alice", strings.Repeat("d", 40)
		pt.gh.publish()
		eventuallyTicket(id, "done", func(t api.Ticket) bool { return t.Stage != nil && *t.Stage == "done" })

		var trace api.TicketTrace
		Eventually(func() bool {
			trace = traceOf(id)
			roots := spansNamed(trace, "ticket")
			return len(roots) == 1 && roots[0].EndTime != nil
		}, 30*time.Second, 300*time.Millisecond).Should(BeTrue(), "the root ends when the ticket is done")

		// One root, with every span from the dispatch request on in its trace.
		root := spansNamed(trace, "ticket")[0]
		Expect(root.ParentSpanId).To(BeNil())
		Expect(traceAttr(root, "agency.ticket.end_reason")).To(Equal("done"))
		Expect(traceAttr(root, "agency.ticket.title")).To(Equal("One hierarchy"))
		for _, s := range trace.Spans {
			if s.TraceId != root.TraceId {
				Expect([]string{"POST /api/v1/tickets", "ticket.create"}).To(ContainElement(s.Name), "only the create request is outside the ticket's trace")
			}
		}
		Expect(spansNamed(trace, "agent.state")).To(BeEmpty())
		Expect(spansNamed(trace, "dispatch")[0].TraceId).To(Equal(root.TraceId))

		// Stages: children of the root, in order, all ended; none for done.
		stages := spansNamed(trace, "ticket.stage")
		var names, reasons []string
		for _, st := range stages {
			Expect(st.ParentSpanId).To(HaveValue(Equal(root.SpanId)))
			Expect(st.EndTime).NotTo(BeNil())
			names = append(names, fmt.Sprint(traceAttr(st, "agency.stage")))
			reasons = append(reasons, fmt.Sprint(traceAttr(st, "agency.stage.end_reason")))
		}
		Expect(names).To(Equal([]string{"backlog", "implement", "pull-request"}))
		Expect(reasons).To(Equal([]string{"dispatched", "transition", "done"}))
		Expect(traceAttr(stages[0], "agency.transition.to")).To(Equal("implement"))
		Expect(traceAttr(stages[1], "agency.transition.to")).To(Equal("pull-request"))

		// Turns: each under the stage it started in, with the rules' start and end reasons.
		type turnShape struct{ stage, agent, start, end string }
		var shapes []turnShape
		turns := spansNamed(trace, "agent.turn")
		for _, tn := range turns {
			Expect(tn.EndTime).NotTo(BeNil())
			parent := parentOf(trace, tn)
			Expect(parent).NotTo(BeNil())
			Expect(parent.Name).To(Equal("ticket.stage"))
			shapes = append(shapes, turnShape{fmt.Sprint(traceAttr(*parent, "agency.stage")), fmt.Sprint(traceAttr(tn, "agency.agent.name")), fmt.Sprint(traceAttr(tn, "agency.turn.start_reason")), fmt.Sprint(traceAttr(tn, "agency.turn.end_reason"))})
		}
		Expect(shapes).To(Equal([]turnShape{
			{"implement", "developer", "dispatch", "handed_on"},
			{"implement", "reviewer", "handoff", "handed_on"},
			{"implement", "developer", "handoff", "handed_on"},
			{"implement", "reviewer", "handoff", "handed_on"},
			{"implement", "developer", "handoff", "stage_ended"},
			// The agent yields at the PR: its turn ends, the ticket waits, and the failed check starts a new turn.
			{"pull-request", "developer", "stage", "waiting_for_pull_request"},
			{"pull-request", "developer", "wakeup", "waiting_for_pull_request"},
		}))
		for _, tn := range turns {
			Expect(traceAttr(tn, "agency.paseo.host.id")).NotTo(BeNil())
			Expect(traceAttr(tn, "agency.paseo.workspace.id")).To(Equal(*getTicket(id).Agent.WorkspaceId))
			if traceAttr(tn, "agency.agent.name") == "developer" {
				Expect(traceAttr(tn, "agency.paseo.agent.id")).To(Equal(receipt.AgentId))
			}
			Expect(tn.Links).NotTo(BeNil())
			Expect(*tn.Links).NotTo(BeEmpty(), "a turn links to what started it")
		}

		// The developer's transitions, attempts and checks are under developer turns.
		transitions := requestsOf(trace, "transitionTicket")
		var agentTransitions int
		for _, req := range transitions {
			if traceAttr(req, "agency.actor.role") != "project_agent" {
				continue
			}
			agentTransitions++
			parent := parentOf(trace, req)
			Expect(parent.Name).To(Equal("agent.turn"))
			Expect(traceAttr(*parent, "agency.agent.name")).To(Equal("developer"))
		}
		Expect(agentTransitions).To(BeNumerically(">=", 3))
		for _, name := range []string{"ticket.transition", "transition.attempt"} {
			for _, s := range spansNamed(trace, name) {
				tn := turnOf(trace, s)
				if traceAttr(*parentOf(trace, s), "agency.actor.role") == "project_agent" || name == "transition.attempt" {
					Expect(tn).NotTo(BeNil(), name)
					Expect(traceAttr(*tn, "agency.agent.name")).To(Equal("developer"), name)
				}
			}
		}
		var counted int
		for _, c := range spansNamed(trace, "transition.check") {
			tn := turnOf(trace, c)
			Expect(tn).NotTo(BeNil(), "a check is under an agent's turn")
			if traceAttr(c, "agency.check.name") == "count" {
				counted++
				Expect(traceAttr(*tn, "agency.agent.name")).To(Equal("developer"), "the stage's check runs under the developer's turn")
			}
		}
		Expect(counted).To(Equal(2))
		// The reviewer's findings and submissions are under the reviewer's turns.
		for _, op := range []string{"createFinding", "submitReview"} {
			reqs := requestsOf(trace, op)
			Expect(reqs).NotTo(BeEmpty(), op)
			for _, req := range reqs {
				parent := parentOf(trace, req)
				Expect(parent.Name).To(Equal("agent.turn"), op)
				Expect(traceAttr(*parent, "agency.agent.name")).To(Equal("reviewer"), op)
			}
		}
		// The admin's requests are under the stage: the dispatch, and the answer.
		stageOf := func(req api.TraceSpan) string {
			parent := parentOf(trace, req)
			Expect(parent.Name).To(Equal("ticket.stage"))
			return fmt.Sprint(traceAttr(*parent, "agency.stage"))
		}
		Expect(stageOf(requestsOf(trace, "launchDispatch")[0])).To(Equal("backlog"))
		Expect(stageOf(requestsOf(trace, "answerQuestion")[0])).To(Equal("pull-request"))
		Expect(parentOf(trace, requestsOf(trace, "askQuestion")[0]).Name).To(Equal("agent.turn"))

		// Polls: none routine; the failing CI check and the merge are recorded under the turn.
		var itemEvent, merged bool
		for _, poll := range spansNamed(trace, "pull_request.poll") {
			Expect(traceAttr(poll, "agency.pull_request.outcome")).NotTo(Equal("unchanged"), "routine polls are not recorded")
			// A poll is under the wait, or under the agent's turn when it lands while that turn is still open (slow CI).
			Expect(parentOf(trace, poll).Name).To(BeElementOf("ticket.wait", "agent.turn"), "polls run while the ticket waits for the PR's human review or during the woken turn")
			if poll.Events != nil {
				for _, e := range *poll.Events {
					if e.Name == "pull_request.item" {
						for _, a := range *e.Attributes {
							if a.Key == "agency.pull_request.item.label" && a.Value == "K1" {
								itemEvent = true
							}
						}
					}
					if e.Name == "pull_request.merged" {
						merged = true
					}
				}
			}
		}
		Expect(itemEvent).To(BeTrue(), "the failing CI check is a pull_request.item event")
		Expect(merged).To(BeTrue(), "the merge is a pull_request.merged event")
		// Agent state changes are events on the turns.
		var states int
		for _, tn := range turns {
			if tn.Events != nil {
				for _, e := range *tn.Events {
					if e.Name == "agent.state" {
						states++
					}
				}
			}
		}
		Expect(states).To(BeNumerically(">", 0))
		text := command("ticket", "trace", id)
		Expect(text).To(And(ContainSubstring("ticket · #"+id+" One hierarchy"), ContainSubstring("ticket.stage · stage=pull-request"), ContainSubstring("agent.turn · agent=reviewer start=handoff"), ContainSubstring("ticket.wait · waiting_for=pull_request"), ContainSubstring("reason=pull_request_check_failed"), ContainSubstring("states: ")))
		Expect(text).NotTo(ContainSubstring("outcome=unchanged"))
	})
	It("keeps a ticket's root, stage and turn open across a server restart and ends them afterwards", Label("restart"), func() {
		workflow := fmt.Sprintf(`apiVersion: agency/v1
kind: Project
metadata:
  project: runtime
spec:
  repository: github.com/example/project
  agentRuntime: {type: paseo, paseo: {projectKey: %s}}
  agents:
    - name: developer
      provider: {kind: mock, mock: {model: e2e-fast-stream, mode: load-test}}
      prompt: Developer standing instructions.
  workflows:
    feature:
      stages:
        - name: design
          agent: developer
          prompt: Design the change.
        - name: implement
          agent: developer
          prompt: Implement the change.
`, projectKey)
		Expect(copyData([]byte(workflow), "/test/runtime.yaml", 0644)).To(Succeed())
		command("apply", "-f", "/test/runtime.yaml")
		var ticket api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "create", "--project", "runtime", "--workflow", "feature", "--title", "Restart in a stage", "-o", "json")), &ticket)).To(Succeed())
		id := strconv.FormatInt(ticket.Id, 10)
		var receipt api.LaunchDispatchReceipt
		Expect(json.Unmarshal([]byte(command("ticket", "dispatch", id, "-o", "json")), &receipt)).To(Succeed())
		worker := agentEnv(id, "developer", receipt.DispatchId)
		Expect(getTicket(id).Stage).To(HaveValue(Equal("design")))
		DeferCleanup(func() {
			if CurrentSpecReport().Failed() {
				fmt.Fprintf(GinkgoWriter, "TICKET TRACE:\n%s\n", command("ticket", "trace", id, "--all"))
			}
		})
		openSpan := func(trace api.TicketTrace, name string) api.TraceSpan {
			var open []api.TraceSpan
			for _, s := range spansNamed(trace, name) {
				if s.EndTime == nil {
					open = append(open, s)
				}
			}
			Expect(open).To(HaveLen(1), "open "+name)
			return open[0]
		}
		before := traceOf(id)
		root, stage, turn := openSpan(before, "ticket"), openSpan(before, "ticket.stage"), openSpan(before, "agent.turn")
		Expect(traceAttr(stage, "agency.stage")).To(Equal("design"))
		Expect(stage.ParentSpanId).To(HaveValue(Equal(root.SpanId)))
		Expect(turn.ParentSpanId).To(HaveValue(Equal(stage.SpanId)))

		Expect(agencyContainer.Stop(ctx, nil)).To(Succeed())
		Expect(agencyContainer.Start(ctx)).To(Succeed())

		after := traceOf(id)
		for _, want := range []api.TraceSpan{root, stage, turn} {
			got := spanByID(after, want.SpanId)
			Expect(got).NotTo(BeNil(), want.Name)
			Expect(got.EndTime).To(BeNil(), want.Name+" must still be open after the restart")
			Expect(got.Status).NotTo(Equal(api.TraceSpanStatus("error")), want.Name)
			Expect(traceAttr(*got, "agency.interrupted")).To(BeNil(), want.Name)
		}
		// The agent's next request is a child of the same turn.
		agentCommand(worker, "ticket", "message", "send", id, "-m", "Anything to know?")
		after = traceOf(id)
		sent := requestsOf(after, "sendMessage")
		Expect(sent).To(HaveLen(1))
		Expect(sent[0].ParentSpanId).To(HaveValue(Equal(turn.SpanId)))

		// The agent moves on: the old stage and turn end, a new stage opens under the same root.
		agentCommand(worker, "ticket", "transition", id)
		Expect(getTicket(id).Stage).To(HaveValue(Equal("implement")))
		after = traceOf(id)
		oldStage, oldTurn := spanByID(after, stage.SpanId), spanByID(after, turn.SpanId)
		Expect(oldStage.EndTime).NotTo(BeNil())
		Expect(traceAttr(*oldStage, "agency.stage.end_reason")).To(Equal("transition"))
		Expect(traceAttr(*oldStage, "agency.transition.to")).To(Equal("implement"))
		Expect(oldTurn.EndTime).NotTo(BeNil())
		Expect(traceAttr(*oldTurn, "agency.turn.end_reason")).To(Equal("stage_ended"))
		next := openSpan(after, "ticket.stage")
		Expect(traceAttr(next, "agency.stage")).To(Equal("implement"))
		Expect(next.ParentSpanId).To(HaveValue(Equal(root.SpanId)))
		Expect(openSpan(after, "ticket").SpanId).To(Equal(root.SpanId))
		Expect(openSpan(after, "agent.turn").ParentSpanId).To(HaveValue(Equal(next.SpanId)))

		// Taking the ticket to done ends the root.
		agentCommand(worker, "ticket", "transition", id)
		Expect(getTicket(id).Stage).To(HaveValue(Equal("done")))
		after = traceOf(id)
		ended := spanByID(after, root.SpanId)
		Expect(ended.EndTime).NotTo(BeNil())
		Expect(traceAttr(*ended, "agency.ticket.end_reason")).To(Equal("done"))
		for _, name := range []string{"ticket.stage", "agent.turn"} {
			for _, s := range spansNamed(after, name) {
				Expect(s.EndTime).NotTo(BeNil(), name)
			}
		}
	})
	// Ticket 43: a turn ends when its agent hands the work to a human, a
	// ticket.wait span shows the wait, and the next wake-up starts a new turn. A
	// dispatched ticket works in its first stage.
	type turnShape43 struct{ stage, agent, start, end string }
	turnShapes := func(trace api.TicketTrace) []turnShape43 {
		var shapes []turnShape43
		for _, tn := range spansNamed(trace, "agent.turn") {
			parent := parentOf(trace, tn)
			Expect(parent).NotTo(BeNil())
			Expect(parent.Name).To(Equal("ticket.stage"))
			end := "running"
			if tn.EndTime != nil {
				end = fmt.Sprint(traceAttr(tn, "agency.turn.end_reason"))
			}
			start := fmt.Sprint(traceAttr(tn, "agency.turn.start_reason"))
			if reason := traceAttr(tn, "agency.turn.wake_reason"); reason != nil {
				start += ":" + fmt.Sprint(reason)
			}
			shapes = append(shapes, turnShape43{fmt.Sprint(traceAttr(*parent, "agency.stage")), fmt.Sprint(traceAttr(tn, "agency.agent.name")), start, end})
		}
		return shapes
	}
	type waitShape43 struct{ stage, waitingFor, end string }
	waitShapes := func(trace api.TicketTrace) []waitShape43 {
		var shapes []waitShape43
		for _, w := range spansNamed(trace, "ticket.wait") {
			parent := parentOf(trace, w)
			Expect(parent).NotTo(BeNil())
			Expect(parent.Name).To(Equal("ticket.stage"))
			end := "running"
			if w.EndTime != nil {
				end = fmt.Sprint(traceAttr(w, "agency.wait.end_reason"))
			}
			shapes = append(shapes, waitShape43{fmt.Sprint(traceAttr(*parent, "agency.stage")), fmt.Sprint(traceAttr(w, "agency.wait.for")), end})
		}
		return shapes
	}
	It("ends the agent's turn while a pull request waits for a human, wakes it into a new turn for a failed check and ends the wait at the merge", func() {
		suffix := strings.TrimPrefix(runtimeName, "runtime-")
		repoName := "pr-" + suffix
		workflow := fmt.Sprintf(`apiVersion: agency/v1
kind: Project
metadata:
  project: runtime
spec:
  repository: github.com/example/%s
  agentRuntime: {type: paseo, paseo: {projectKey: %s}}
  agents:
    - name: developer
      provider: {kind: mock, mock: {model: e2e-fast-stream, mode: load-test}}
      prompt: Developer standing instructions.
  workflows:
    task:
      stages:
        - name: implement
          agent: developer
          prompt: Implement the change.
        - name: pull-request
          agent: developer
          prompt: PR-STAGE-PROMPT open the pull request.
          pullRequest: {maxRounds: 5}
`, repoName, projectKey)
		Expect(copyData([]byte(workflow), "/test/runtime.yaml", 0644)).To(Succeed())
		command("apply", "-f", "/test/runtime.yaml")
		var ticket api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "create", "--project", "runtime", "--workflow", "task", "--title", "Wait for a human", "-o", "json")), &ticket)).To(Succeed())
		id := strconv.FormatInt(ticket.Id, 10)
		var receipt api.LaunchDispatchReceipt
		Expect(json.Unmarshal([]byte(command("ticket", "dispatch", id, "-o", "json")), &receipt)).To(Succeed())
		DeferCleanup(func() {
			if CurrentSpecReport().Failed() {
				fmt.Fprintf(GinkgoWriter, "TICKET TRACE:\n%s\n", command("ticket", "trace", id, "--all"))
			}
		})
		origin := testDir + "/origin.git"
		runtimeCommand("git", "init", "-q", "--bare", origin)
		runtimeCommand("git", "-C", receipt.Workspace.Directory, "remote", "add", "origin", origin)
		pt := &prTicket{reviewTicket: reviewTicket{id: id, dir: receipt.Workspace.Directory, dispatch: receipt.DispatchId, developer: agentEnv(id, "developer", receipt.DispatchId)},
			repoName: repoName, origin: origin, branch: strings.TrimSpace(runtimeCommand("git", "-C", receipt.Workspace.Directory, "rev-parse", "--abbrev-ref", "HEAD"))}
		pt.gh = &fakeGitHub{ctx: ctx, agency: agencyContainer, owner: "example", name: repoName, prs: map[int]*ghPR{}}
		code, output, err := execInContainer(ctx, agencyContainer, "mkdir", "-p", "/tmp/fake-gh")
		Expect(err).NotTo(HaveOccurred())
		Expect(code).To(Equal(0), output)
		pt.gh.publish()

		// The dispatch moves the ticket into its first stage: the agent works there, not in backlog.
		Expect(getTicket(id).Stage).To(HaveValue(Equal("implement")), "a dispatched ticket starts in its first stage")
		trace := traceOf(id)
		Expect(turnShapes(trace)).To(Equal([]turnShape43{{"implement", "developer", "dispatch", "running"}}))
		backlog := spansNamed(trace, "ticket.stage")[0]
		Expect(traceAttr(backlog, "agency.stage")).To(Equal("backlog"))
		Expect(backlog.EndTime).NotTo(BeNil(), "the backlog stage ends at dispatch")
		Expect(traceAttr(backlog, "agency.stage.end_reason")).To(Equal("dispatched"))
		commitWork(pt.reviewTicket, "change.md", "# Change")
		Expect(agentCommand(pt.developer, "ticket", "transition", id, "-o", "json")).To(ContainSubstring(`"stage":"pull-request"`))

		// The agent opens the PR and yields: its turn ends and the ticket waits for the PR.
		pr := startWatch(pt)
		trace = traceOf(id)
		Expect(turnShapes(trace)).To(Equal([]turnShape43{
			{"implement", "developer", "dispatch", "stage_ended"},
			{"pull-request", "developer", "stage", "waiting_for_pull_request"},
		}))
		Expect(waitShapes(trace)).To(Equal([]waitShape43{{"pull-request", "pull_request", "running"}}))

		// CI fails: Agency wakes the agent into a new turn and the wait ends.
		pr.Checks = []ghCheck{{Name: "unit", Status: "COMPLETED", Conclusion: "FAILURE", Run: 101}}
		pt.gh.publish()
		waitForRound(id, 1)
		Eventually(func() []turnShape43 { return turnShapes(traceOf(id)) }, 30*time.Second, 300*time.Millisecond).Should(Equal([]turnShape43{
			{"implement", "developer", "dispatch", "stage_ended"},
			{"pull-request", "developer", "stage", "waiting_for_pull_request"},
			{"pull-request", "developer", "wakeup:pull_request_check_failed", "running"},
		}))
		Expect(waitShapes(traceOf(id))).To(Equal([]waitShape43{{"pull-request", "pull_request", "wakeup"}}))

		// The agent fixes CI and submits the round: the turn ends and the ticket waits again.
		head := pushWork(pt, "change.md", "fix CI")
		pr.Head, pr.Checks = head, []ghCheck{{Name: "unit", Status: "COMPLETED", Conclusion: "SUCCESS", Run: 102}}
		pt.gh.publish()
		Expect(requestTransition(pt.developer, id).Verification.Status).To(Equal("waiting_for_pull_request"))
		trace = traceOf(id)
		Expect(turnShapes(trace)[2].end).To(Equal("waiting_for_pull_request"))
		Expect(waitShapes(trace)).To(Equal([]waitShape43{{"pull-request", "pull_request", "wakeup"}, {"pull-request", "pull_request", "running"}}))

		// The merge ends the wait with the stage and the ticket.
		pr.State, pr.Merged, pr.MergedBy, pr.MergeCommit = "MERGED", true, "alice", strings.Repeat("d", 40)
		pt.gh.publish()
		eventuallyTicket(id, "done", func(t api.Ticket) bool { return t.Stage != nil && *t.Stage == "done" })
		trace = traceOf(id)
		Expect(waitShapes(trace)).To(Equal([]waitShape43{{"pull-request", "pull_request", "wakeup"}, {"pull-request", "pull_request", "done"}}))
		Expect(turnShapes(trace)).To(Equal([]turnShape43{
			{"implement", "developer", "dispatch", "stage_ended"},
			{"pull-request", "developer", "stage", "waiting_for_pull_request"},
			{"pull-request", "developer", "wakeup:pull_request_check_failed", "waiting_for_pull_request"},
		}))
		text := command("ticket", "trace", id)
		Expect(text).To(And(ContainSubstring("ticket.wait"), ContainSubstring("end=waiting_for_pull_request"), ContainSubstring("start=wakeup")))
	})
	It("ends the agent's turn at a human gate, keeps the wait across a restart and wakes the agent into a new turn after the approval", Label("restart"), func() {
		workflow := fmt.Sprintf(`apiVersion: agency/v1
kind: Project
metadata:
  project: runtime
spec:
  repository: github.com/example/project
  agentRuntime: {type: paseo, paseo: {projectKey: %s}}
  agents:
    - name: developer
      provider: {kind: mock, mock: {model: e2e-fast-stream, mode: load-test}}
      prompt: Developer standing instructions.
  workflows:
    feature:
      stages:
        - name: design
          agent: developer
          prompt: Design the change.
          verification:
            gates:
              - name: acceptance
`, projectKey)
		Expect(copyData([]byte(workflow), "/test/runtime.yaml", 0644)).To(Succeed())
		command("apply", "-f", "/test/runtime.yaml")
		var ticket api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "create", "--project", "runtime", "--workflow", "feature", "--title", "Wait for approval", "-o", "json")), &ticket)).To(Succeed())
		id := strconv.FormatInt(ticket.Id, 10)
		var receipt api.LaunchDispatchReceipt
		Expect(json.Unmarshal([]byte(command("ticket", "dispatch", id, "-o", "json")), &receipt)).To(Succeed())
		DeferCleanup(func() {
			if CurrentSpecReport().Failed() {
				fmt.Fprintf(GinkgoWriter, "TICKET TRACE:\n%s\n", command("ticket", "trace", id, "--all"))
			}
		})
		worker := agentEnv(id, "developer", receipt.DispatchId)
		Expect(getTicket(id).Stage).To(HaveValue(Equal("design")), "a dispatched ticket starts in its first stage")

		// The agent asks to leave the stage and the gate makes it wait for a human.
		Expect(requestTransition(worker, id).Verification.Status).To(Equal("waiting_for_human"))
		before := traceOf(id)
		Expect(turnShapes(before)).To(Equal([]turnShape43{{"design", "developer", "dispatch", "waiting_for_human"}}))
		Expect(waitShapes(before)).To(Equal([]waitShape43{{"design", "approval", "running"}}))
		wait := spansNamed(before, "ticket.wait")[0]

		// The wait survives a restart with the same span.
		Expect(agencyContainer.Stop(ctx, nil)).To(Succeed())
		Expect(agencyContainer.Start(ctx)).To(Succeed())
		after := spanByID(traceOf(id), wait.SpanId)
		Expect(after).NotTo(BeNil())
		Expect(after.EndTime).To(BeNil(), "the wait stays open across the restart")
		Expect(traceAttr(*after, "agency.interrupted")).To(BeNil())

		// The admin accepts: the wait ends, and the approval wake-up starts a new turn.
		gates := getTicket(id).HumanGates
		Expect(gates).NotTo(BeNil())
		command("ticket", "accept", "--approval", (*gates)[0].Id, id)
		Eventually(func() []turnShape43 { return turnShapes(traceOf(id)) }, 60*time.Second, 300*time.Millisecond).Should(Equal([]turnShape43{
			{"design", "developer", "dispatch", "waiting_for_human"},
			{"design", "developer", "wakeup:approval", "running"},
		}))
		Expect(waitShapes(traceOf(id))).To(Equal([]waitShape43{{"design", "approval", "approved"}}))

		// The retried transition passes and finishes the ticket in the woken turn.
		agentCommand(worker, "ticket", "transition", id)
		Expect(getTicket(id).Stage).To(HaveValue(Equal("done")))
		Expect(turnShapes(traceOf(id))).To(Equal([]turnShape43{
			{"design", "developer", "dispatch", "waiting_for_human"},
			{"design", "developer", "wakeup:approval", "done"},
		}))
	})
	It("shows a running check as running until it finishes", func() {
		Expect(copyData([]byte(checkWorkflow("while [ ! -f check-marker ]; do sleep 0.2; done")), "/test/runtime.yaml", 0644)).To(Succeed())
		command("apply", "-f", "/test/runtime.yaml")
		var ticket api.Ticket
		Expect(json.Unmarshal([]byte(command("ticket", "create", "--project", "runtime", "--workflow", "feature", "--title", "Running check", "-o", "json")), &ticket)).To(Succeed())
		id := strconv.FormatInt(ticket.Id, 10)
		command("ticket", "dispatch", id, "-o", "json")
		command("ticket", "transition", id)
		finished := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(finished)
			command("ticket", "transition", id)
		}()
		var running api.TraceSpan
		Eventually(func() bool {
			for _, s := range spansNamed(traceOf(id), "transition.check") {
				if s.EndTime == nil {
					running = s
					return true
				}
			}
			return false
		}, 60*time.Second, 300*time.Millisecond).Should(BeTrue(), "the check never showed as running")
		Expect(traceAttr(running, "agency.check.name")).To(Equal("tests"))
		Expect(command("ticket", "trace", id)).To(And(ContainSubstring("▶"), ContainSubstring("running for")))
		runtimeCommand("touch", workspaceDir(id)+"/check-marker")
		Eventually(finished, 90*time.Second).Should(BeClosed())
		var check api.TraceSpan
		Eventually(func() bool {
			for _, s := range spansNamed(traceOf(id), "transition.check") {
				if s.SpanId == running.SpanId && s.EndTime != nil {
					check = s
					return true
				}
			}
			return false
		}, 30*time.Second, 300*time.Millisecond).Should(BeTrue())
		Expect(check.Status).To(Equal(api.TraceSpanStatus("ok")))
		Eventually(func() bool { t := getTicket(id); return t.Handoff != nil && t.Handoff.Status == "sent" }, 60*time.Second, 200*time.Millisecond).Should(BeTrue())
	})
	It("lets a worker read its own ticket's trace and nobody else's", func() {
		id := createRuntimeTicket("Trace access")
		var receipt api.LaunchDispatchReceipt
		Expect(json.Unmarshal([]byte(command("ticket", "dispatch", id, "-o", "json")), &receipt)).To(Succeed())
		otherID := createStandalone(command)
		worker := agentEnv(id, "developer", receipt.DispatchId)
		var own api.TicketTrace
		Expect(json.Unmarshal([]byte(agentCommand(worker, "ticket", "trace", id, "-o", "json")), &own)).To(Succeed())
		Expect(spansNamed(own, "dispatch")).To(HaveLen(1))
		code, output := asAgent(worker, "ticket", "trace", otherID)
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("403"))
		Expect(traceOf(otherID).Spans).NotTo(BeNil())
		code, output = run("ticket", "trace", "999999")
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("404"))
	})
	It("keeps the trace across a server restart and deletes it with the ticket", Label("restart"), func() {
		id := createRuntimeTicket("Restart trace")
		var receipt api.LaunchDispatchReceipt
		Expect(json.Unmarshal([]byte(command("ticket", "dispatch", id, "-o", "json")), &receipt)).To(Succeed())
		before := traceOf(id)
		Expect(spansNamed(before, "dispatch")).To(HaveLen(1))
		for _, name := range []string{"ticket", "ticket.stage", "agent.turn"} {
			Expect(spansNamed(before, name)).NotTo(BeEmpty(), name)
		}
		Expect(agencyContainer.Stop(ctx, nil)).To(Succeed())
		Expect(agencyContainer.Start(ctx)).To(Succeed())
		after := traceOf(id)
		for _, s := range before.Spans {
			found := spanByID(after, s.SpanId)
			Expect(found).NotTo(BeNil(), s.Name)
			Expect(found.Name).To(Equal(s.Name))
			// The open ticket, stage and turn are not interrupted by the restart.
			if s.EndTime == nil && (s.Name == "ticket" || s.Name == "ticket.stage" || s.Name == "agent.turn") {
				Expect(found.EndTime).To(BeNil(), s.Name+" must stay open across the restart")
				Expect(found.Status).NotTo(Equal(api.TraceSpanStatus("error")), s.Name)
				Expect(traceAttr(*found, "agency.interrupted")).To(BeNil(), s.Name)
			}
		}
		command("ticket", "archive", id)
		Expect(spansNamed(traceOf(id), "ticket.archive")).To(HaveLen(1), "archiving keeps the trace")
		command("ticket", "delete", id)
		code, output := run("ticket", "trace", id)
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("404"))
	})
	It("keeps working when the trace database cannot be opened", Label("restart"), func() {
		code, output, err := execInContainer(ctx, agencyContainer, "sh", "-c", "rm -f /tmp/agency-trace.db /tmp/agency-trace.db-wal /tmp/agency-trace.db-shm && mkdir /tmp/agency-trace.db")
		Expect(err).NotTo(HaveOccurred())
		Expect(code).To(Equal(0), output)
		Expect(agencyContainer.Stop(ctx, nil)).To(Succeed())
		Expect(agencyContainer.Start(ctx)).To(Succeed())
		id := createRuntimeTicket("No trace")
		var receipt api.LaunchDispatchReceipt
		Expect(json.Unmarshal([]byte(command("ticket", "dispatch", id, "-o", "json")), &receipt)).To(Succeed())
		Expect(getTicket(id).Stage).To(HaveValue(Equal("design")))
		code, output = run("ticket", "trace", id)
		Expect(code).NotTo(Equal(0))
		Expect(output).To(ContainSubstring("503"))
	})
})

// ghPR is a pull request as the fake gh on the Agency server reports it. The
// tests edit it and publish it to the state file the fake reads.
type ghPR struct {
	Number                                           int
	Branch, Head, Base, State, MergedBy, MergeCommit string
	Merged, Draft                                    bool
	Mergeable, MergeState, Decision                  string
	Checks                                           []ghCheck
	Threads                                          []ghThread
	Comments                                         []ghComment
	// BaseHead and BehindBy are what GitHub's comparison of the base with the
	// head branch reports. Compare selects what is published: "" (known),
	// "stale" (the comparison is for an older head), "none" (the head ref cannot
	// be resolved: compare is null with a NOT_FOUND error) or "noBase" (the base
	// ref is null).
	BaseHead string
	BehindBy int
	Compare  string
}

type ghCheck struct {
	Name, Status, Conclusion string
	Run                      int
}

type ghComment struct {
	ID, Author, Body string
	Database         int
	At               time.Time
}

type ghThread struct {
	ID       string
	Resolved bool
	Comments []ghComment
}

func ghUser(login string) map[string]any {
	return map[string]any{"__typename": "User", "login": login}
}

func (p *ghPR) node(repo string) map[string]any {
	checks := []any{}
	for _, c := range p.Checks {
		var conclusion any
		if c.Conclusion != "" {
			conclusion = c.Conclusion
		}
		checks = append(checks, map[string]any{"__typename": "CheckRun", "name": c.Name, "status": c.Status, "conclusion": conclusion,
			"detailsUrl": fmt.Sprintf("https://github.com/%s/actions/runs/%d", repo, c.Run), "checkSuite": map[string]any{"workflowRun": map[string]any{"databaseId": c.Run}}})
	}
	page := map[string]any{"hasNextPage": false, "endCursor": ""}
	comment := func(c ghComment) map[string]any {
		return map[string]any{"id": c.ID, "databaseId": c.Database, "author": ghUser(c.Author), "body": c.Body, "url": fmt.Sprintf("https://github.com/%s/pull/%d#discussion_%s", repo, p.Number, c.ID), "createdAt": c.At.UTC().Format(time.RFC3339)}
	}
	threads := []any{}
	for _, t := range p.Threads {
		comments := []any{}
		for _, c := range t.Comments {
			comments = append(comments, comment(c))
		}
		threads = append(threads, map[string]any{"id": t.ID, "isResolved": t.Resolved, "isOutdated": false, "path": "feature.txt", "line": 1, "comments": map[string]any{"pageInfo": page, "nodes": comments}})
	}
	conversation := []any{}
	for _, c := range p.Comments {
		conversation = append(conversation, comment(c))
	}
	var baseRef any
	switch p.Compare {
	case "noBase":
	case "none":
		baseRef = map[string]any{"target": map[string]any{"oid": p.BaseHead}, "unresolvable": true}
	default:
		headTarget, status := p.Head, "AHEAD"
		if p.Compare == "stale" {
			headTarget = strings.Repeat("0", 40)
		}
		if p.BehindBy > 0 {
			status = "DIVERGED"
		}
		baseRef = map[string]any{"target": map[string]any{"oid": p.BaseHead}, "compare": map[string]any{"status": status, "aheadBy": 1, "behindBy": p.BehindBy, "headTarget": map[string]any{"oid": headTarget}}}
	}
	var decision, mergedBy, mergeCommit, mergedAt any
	if p.Decision != "" {
		decision = p.Decision
	}
	if p.Merged {
		mergedBy, mergeCommit, mergedAt = map[string]any{"login": p.MergedBy}, map[string]any{"oid": p.MergeCommit}, time.Now().UTC().Format(time.RFC3339)
	}
	return map[string]any{"id": fmt.Sprintf("PR_%d", p.Number), "number": p.Number, "url": fmt.Sprintf("https://github.com/%s/pull/%d", repo, p.Number),
		"state": p.State, "merged": p.Merged, "mergedAt": mergedAt, "isDraft": p.Draft, "author": ghUser("agency-bot"), "mergedBy": mergedBy, "mergeCommit": mergeCommit,
		"headRefName": p.Branch, "headRefOid": p.Head, "baseRefName": p.Base, "isCrossRepository": false, "baseRef": baseRef,
		"mergeable": p.Mergeable, "mergeStateStatus": p.MergeState, "reviewDecision": decision, "reviewRequests": map[string]any{"nodes": []any{}},
		"commits":       map[string]any{"nodes": []any{map[string]any{"commit": map[string]any{"oid": p.Head, "statusCheckRollup": map[string]any{"contexts": map[string]any{"pageInfo": page, "nodes": checks}}}}}},
		"reviewThreads": map[string]any{"pageInfo": page, "nodes": threads},
		"comments":      map[string]any{"pageInfo": page, "nodes": conversation},
		"reviews":       map[string]any{"pageInfo": page, "nodes": []any{}}}
}

// fakeGitHub publishes pull requests to the fake gh on the Agency server.
type fakeGitHub struct {
	ctx         context.Context
	agency      testcontainers.Container
	owner, name string
	prs         map[int]*ghPR
}

func (g *fakeGitHub) repository() string { return g.owner + "/" + g.name }

// open registers a new open PR for a branch and publishes it.
func (g *fakeGitHub) open(number int, branch, head string) *ghPR {
	pr := &ghPR{Number: number, Branch: branch, Head: head, Base: "main", BaseHead: strings.Repeat("b", 40), State: "OPEN", Mergeable: "MERGEABLE", MergeState: "CLEAN",
		Checks: []ghCheck{{Name: "unit", Status: "COMPLETED", Conclusion: "SUCCESS", Run: 100 + number}}}
	g.prs[number] = pr
	g.publish()
	return pr
}

// publish writes the state file atomically, so that a poll never reads half of it.
func (g *fakeGitHub) publish() {
	nodes := map[string]any{}
	for number, pr := range g.prs {
		nodes[strconv.Itoa(number)] = pr.node(g.repository())
	}
	data, err := json.Marshal(map[string]any{"pullRequests": nodes})
	Expect(err).NotTo(HaveOccurred())
	path := fmt.Sprintf("/tmp/fake-gh/%s__%s.json", g.owner, g.name)
	Expect(g.agency.CopyToContainer(g.ctx, data, path+".tmp", 0o644)).To(Succeed())
	code, output, err := execInContainer(g.ctx, g.agency, "mv", path+".tmp", path)
	Expect(err).NotTo(HaveOccurred())
	Expect(code).To(Equal(0), output)
}

type ghCall struct {
	Args      []string `json:"args"`
	Mutation  bool     `json:"mutation"`
	AgencyEnv []string `json:"agencyEnv"`
	Token     string   `json:"token"`
	// CompareRepos are the repositories whose pull request the query asked to compare.
	CompareRepos []string `json:"compareRepos"`
}

func (g *fakeGitHub) calls() []ghCall {
	code, output, err := execInContainer(g.ctx, g.agency, "cat", "/tmp/fake-gh/calls.log")
	Expect(err).NotTo(HaveOccurred())
	Expect(code).To(Equal(0), output)
	var calls []ghCall
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		var call ghCall
		Expect(json.Unmarshal([]byte(line), &call)).To(Succeed(), line)
		calls = append(calls, call)
	}
	return calls
}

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

// startPaseoProxy starts testdata/paseo-proxy.mjs in the Paseo container on
// port 6868, controlled through files in /test/proxy.
func startPaseoProxy(ctx context.Context, container testcontainers.Container) error {
	if err := container.CopyFileToContainer(ctx, "testdata/paseo-proxy.mjs", "/opt/agency-test/paseo-proxy.mjs", 0o644); err != nil {
		return err
	}
	code, output, err := execInContainer(ctx, container, "sh", "-c", "mkdir -p /test/proxy && setsid nohup node /opt/agency-test/paseo-proxy.mjs /test/proxy 6868 >/test/proxy/log 2>&1 &")
	if err == nil && code != 0 {
		err = fmt.Errorf("start Paseo proxy: %d %s", code, output)
	}
	for deadline := time.Now().Add(30 * time.Second); err == nil; {
		if code, _, _ := execInContainer(ctx, container, "test", "-f", "/test/proxy/ready"); code == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			_, log, _ := execInContainer(ctx, container, "cat", "/test/proxy/log")
			return fmt.Errorf("the Paseo proxy did not start: %s", log)
		}
		time.Sleep(200 * time.Millisecond)
	}
	return err
}

// withPaseo runs fn on a connection to the Paseo daemon at endpoint.
func withPaseo(endpoint string, fn func(context.Context, *paseo.Client) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, err := paseo.Dial(ctx, paseo.Options{Endpoint: endpoint, ClientID: "agency-integration"})
	if err != nil {
		return err
	}
	defer c.Close()
	return fn(ctx, c)
}

// addPaseoProject registers the repository at path, a path in the Paseo
// container, and returns its project ID and key.
func addPaseoProject(endpoint, path string) (string, string) {
	var id string
	var key string
	GinkgoHelper()
	Expect(withPaseo(endpoint, func(ctx context.Context, c *paseo.Client) error {
		project, err := c.AddProject(ctx, path)
		if err == nil {
			id, key = project.ProjectId, paseo.Value(project.ProjectKey)
		}
		return err
	})).To(Succeed())
	Expect(id).NotTo(BeEmpty())
	Expect(key).NotTo(BeEmpty())
	return id, key
}

func projectIDForPath(endpoint, path string) (string, error) {
	var id string
	err := withPaseo(endpoint, func(ctx context.Context, c *paseo.Client) error {
		projects, err := c.ListProjects(ctx)
		for _, p := range projects {
			if p.ProjectRootPath == path {
				id = p.ProjectId
			}
		}
		return err
	})
	return id, err
}

// deleteOwnedProject also handles partial setup where project creation succeeded
// but its response was lost. The path must be a test-owned, per-spec location.
func deleteOwnedProject(endpoint, path, id string) error {
	if id == "" {
		var err error
		id, err = projectIDForPath(endpoint, path)
		if err != nil {
			return err
		}
	}
	if id == "" {
		return nil
	}
	return withPaseo(endpoint, func(ctx context.Context, c *paseo.Client) error { return c.RemoveProject(ctx, id) })
}

// renderTimeline is an agent's timeline as `paseo logs` prints it: user
// messages prefixed with [User], other items by their text.
func renderTimeline(entries []protocol.AgentTimelineEntryPayload) string {
	var b strings.Builder
	for _, entry := range entries {
		data, err := json.Marshal(entry.Item)
		if err != nil {
			continue
		}
		var item struct{ Type, Text string }
		if json.Unmarshal(data, &item) != nil || item.Text == "" {
			continue
		}
		if item.Type == "user_message" {
			b.WriteString("[User] ")
		}
		b.WriteString(item.Text)
		b.WriteString("\n")
	}
	return b.String()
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
