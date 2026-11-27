//go:build e2e

package e2e_test

import (
	"agency/internal/api"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/testcontainers/testcontainers-go"
	tc_exec "github.com/testcontainers/testcontainers-go/exec"
	"github.com/testcontainers/testcontainers-go/network"
	"github.com/testcontainers/testcontainers-go/wait"
)

// config is what e2e/run.sh hands the suite.
type config struct {
	Image, SigningKey, Token, APIKey, Model, Artifacts string
	// Timeout bounds each wait for agent progress. Stall bounds how long a
	// ticket may sit idle, waiting for something the spec did not expect.
	Timeout, Stall time.Duration
}

var cfg config

func loadConfig() {
	cfg = config{
		Image:      os.Getenv("AGENCY_E2E_IMAGE"),
		SigningKey: os.Getenv("AGENCY_E2E_SIGNING_KEY"),
		Token:      os.Getenv("AGENCY_E2E_TOKEN"),
		APIKey:     os.Getenv("AGENCY_E2E_OPENCODE_API_KEY"),
		Model:      os.Getenv("AGENCY_E2E_MODEL"),
		Artifacts:  os.Getenv("AGENCY_E2E_ARTIFACTS"),
		Timeout:    duration("AGENCY_E2E_TIMEOUT", 10*time.Minute),
		Stall:      duration("AGENCY_E2E_STALL_TIMEOUT", 90*time.Second),
	}
	for name, value := range map[string]string{"AGENCY_E2E_IMAGE": cfg.Image, "AGENCY_E2E_SIGNING_KEY": cfg.SigningKey, "AGENCY_E2E_TOKEN": cfg.Token, "AGENCY_E2E_OPENCODE_API_KEY": cfg.APIKey, "AGENCY_E2E_MODEL": cfg.Model, "AGENCY_E2E_ARTIFACTS": cfg.Artifacts} {
		Expect(value).NotTo(BeEmpty(), "%s is not set; run the suite with mise run e2e", name)
	}
}

func duration(name string, fallback time.Duration) time.Duration {
	value := os.Getenv(name)
	if value == "" {
		return fallback
	}
	d, err := time.ParseDuration(value)
	Expect(err).NotTo(HaveOccurred(), "%s must be a Go duration such as 10m", name)
	return d
}

// stack is one spec's own Agency server and Paseo daemon with a real provider.
// Agents run for minutes, so a few seconds of startup per spec buys isolation
// and simple cleanup.
type stack struct {
	ctx           context.Context
	paseo, agency testcontainers.Container
	projectKey    string
	artifacts     string
	tickets       []string
	timeline      *os.File
}

const projectPath = "/test/project"

func startStack() *stack {
	GinkgoHelper()
	ctx := context.Background()
	s := &stack{ctx: ctx}
	s.artifacts = filepath.Join(cfg.Artifacts, specSlug())
	Expect(os.MkdirAll(s.artifacts, 0o700)).To(Succeed())
	var err error
	s.timeline, err = os.Create(filepath.Join(s.artifacts, "timeline.txt"))
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(s.timeline.Close)

	nw, err := network.New(ctx)
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(func() { Expect(nw.Remove(context.Background())).To(Succeed()) })
	s.agency, err = testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image: cfg.Image, Entrypoint: []string{"/usr/bin/tini", "-g", "--", "/usr/local/bin/agency"}, Cmd: []string{"serve"},
			Env:      map[string]string{"AGENCY_SIGNING_KEY": cfg.SigningKey, "AGENCY_SERVER_ADDR": "0.0.0.0:8080", "AGENCY_SERVER_DB_PATH": "/tmp/agency.db", "AGENCY_SERVER_PASEO_HOST": "paseo:6767", "AGENCY_SERVER_ADVERTISED_URL": "http://agency:8080"},
			Networks: []string{nw.Name}, NetworkAliases: map[string][]string{nw.Name: {"agency"}},
			WaitingFor: wait.ForExec([]string{"node", "-e", `fetch("http://127.0.0.1:8080/api/v1/board").then(r=>{if(r.status!==401)process.exit(1)}).catch(()=>process.exit(1))`}).WithStartupTimeout(60 * time.Second),
		}, Started: true,
	})
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(func() { Expect(s.agency.Terminate(context.Background())).To(Succeed()) })
	s.paseo, err = testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image: cfg.Image,
			Env: map[string]string{
				"AGENCY_SERVER": "http://agency:8080", "AGENCY_TOKEN": cfg.Token, "PASEO_HOSTNAMES": "paseo",
				"AGENCY_TEST_PROVIDERS": "opencode", "OPENCODE_API_KEY": cfg.APIKey,
				"GIT_AUTHOR_NAME": "Agency E2E Agent", "GIT_AUTHOR_EMAIL": "e2e-agent@example.invalid",
				"GIT_COMMITTER_NAME": "Agency E2E Agent", "GIT_COMMITTER_EMAIL": "e2e-agent@example.invalid",
			},
			Networks: []string{nw.Name}, NetworkAliases: map[string][]string{nw.Name: {"paseo"}},
			WaitingFor: wait.ForExec([]string{"test", "-f", "/test/ready.json"}).WithStartupTimeout(180 * time.Second),
		}, Started: true,
	})
	if s.paseo != nil {
		DeferCleanup(func() { Expect(s.paseo.Terminate(context.Background())).To(Succeed()) })
	}
	Expect(err).NotTo(HaveOccurred())
	// Cleanups run in reverse order: collect before the containers go away.
	DeferCleanup(s.collect)
	var ready struct {
		ProjectKey string `json:"projectKey"`
	}
	Expect(json.Unmarshal([]byte(s.mustExec("cat", "/test/ready.json")), &ready)).To(Succeed())
	s.projectKey = ready.ProjectKey
	Expect(s.projectKey).NotTo(BeEmpty())
	return s
}

func specSlug() string {
	name := strings.ToLower(CurrentSpecReport().LeafNodeText)
	name = strings.Trim(regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(name, "-"), "-")
	if len(name) > 60 {
		name = name[:60]
	}
	return fmt.Sprintf("%s-%d", name, GinkgoParallelProcess())
}

func (s *stack) exec(args ...string) (int, string) {
	code, reader, err := s.paseo.Exec(s.ctx, args, tc_exec.Multiplexed())
	Expect(err).NotTo(HaveOccurred())
	output, err := io.ReadAll(reader)
	Expect(err).NotTo(HaveOccurred())
	return code, string(output)
}

func (s *stack) mustExec(args ...string) string {
	GinkgoHelper()
	code, output := s.exec(args...)
	Expect(code).To(Equal(0), "%v: %s", args, output)
	return output
}

// agencyCLI runs the real CLI as the admin.
func (s *stack) agencyCLI(args ...string) string {
	GinkgoHelper()
	return s.mustExec(append([]string{"agency"}, args...)...)
}

// apply installs a testdata workflow for this stack's Paseo project and model.
func (s *stack) apply(fixture string) {
	GinkgoHelper()
	data, err := os.ReadFile(filepath.Join("testdata", fixture))
	Expect(err).NotTo(HaveOccurred())
	text := strings.NewReplacer("PROJECT_KEY", s.projectKey, "MODEL", cfg.Model).Replace(string(data))
	Expect(s.paseo.CopyToContainer(s.ctx, []byte(text), "/test/"+fixture, 0o644)).To(Succeed())
	s.agencyCLI("apply", "-f", "/test/"+fixture)
}

// createTicket creates a ticket in the e2e project's feature workflow.
func (s *stack) createTicket(title, description string) string {
	GinkgoHelper()
	var ticket api.Ticket
	Expect(json.Unmarshal([]byte(s.agencyCLI("ticket", "create", "--project", "e2e", "--workflow", "feature", "--title", title, "--description", description, "-o", "json")), &ticket)).To(Succeed())
	id := strconv.FormatInt(ticket.Id, 10)
	s.tickets = append(s.tickets, id)
	return id
}

func (s *stack) dispatch(id string) api.LaunchDispatchReceipt {
	GinkgoHelper()
	var receipt api.LaunchDispatchReceipt
	Expect(json.Unmarshal([]byte(s.agencyCLI("ticket", "dispatch", id, "-o", "json")), &receipt)).To(Succeed())
	s.logf("ticket %s dispatched to agent %s on branch %s", id, receipt.AgentId, receipt.Workspace.Branch)
	return receipt
}

func (s *stack) ticket(id string) api.Ticket {
	GinkgoHelper()
	var ticket api.Ticket
	Expect(json.Unmarshal([]byte(s.agencyCLI("ticket", "show", id, "-o", "json")), &ticket)).To(Succeed())
	return ticket
}

// await polls the ticket until done reports true. Agents are not deterministic,
// so it fails early instead of waiting out the timeout when the ticket fails,
// ends, or sits idle for longer than the stall timeout in a state the spec did
// not ask for.
func (s *stack) await(id, what string, done func(api.Ticket) bool) api.Ticket {
	GinkgoHelper()
	deadline := time.Now().Add(cfg.Timeout)
	var idleSince time.Time
	last := ""
	for {
		t := s.ticket(id)
		if state := describe(t); state != last {
			s.logf("ticket %s: %s", id, state)
			last = state
		}
		if done(t) {
			return t
		}
		switch t.Status {
		case api.TicketStatusFailed:
			Fail(fmt.Sprintf("ticket %s failed while waiting for %s: %s", id, what, last))
		case api.TicketStatusDone, api.TicketStatusArchived:
			Fail(fmt.Sprintf("ticket %s ended while waiting for %s: %s", id, what, last))
		case api.TicketStatusAwaitingInput, api.TicketStatusAwaitingGate:
			if idleSince.IsZero() {
				idleSince = time.Now()
			} else if time.Since(idleSince) > cfg.Stall {
				Fail(fmt.Sprintf("ticket %s stalled for %s while waiting for %s: %s", id, cfg.Stall, what, last))
			}
		default:
			idleSince = time.Time{}
		}
		if time.Now().After(deadline) {
			Fail(fmt.Sprintf("timed out after %s waiting for %s on ticket %s: %s", cfg.Timeout, what, id, last))
		}
		time.Sleep(3 * time.Second)
	}
}

func describe(t api.Ticket) string {
	parts := []string{"stage=" + value(t.Stage), "status=" + string(t.Status)}
	if t.Agent != nil {
		parts = append(parts, "agent="+value(t.Agent.Name))
	}
	if v := t.Verification; v != nil {
		parts = append(parts, fmt.Sprintf("verification=%s->%s:%s", v.From, v.To, v.Status))
	}
	if t.StatusReason != nil && *t.StatusReason != "" {
		parts = append(parts, fmt.Sprintf("reason=%q", *t.StatusReason))
	}
	return strings.Join(parts, " ")
}

func value(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func (s *stack) logf(format string, args ...any) {
	line := time.Now().Format(time.TimeOnly) + " " + fmt.Sprintf(format, args...)
	GinkgoWriter.Println(line)
	_, _ = fmt.Fprintln(s.timeline, line)
}

// file reads a file from a ticket branch as committed by the agent.
func (s *stack) file(branch, name string) string {
	GinkgoHelper()
	return s.mustExec("git", "-C", projectPath, "show", branch+":"+name)
}

type session struct {
	ID       string `json:"Id"`
	Provider string `json:"Provider"`
	Model    string `json:"Model"`
	Mode     string `json:"Mode"`
}

// sessions are the Paseo agents Agency started for a ticket.
func (s *stack) sessions(id string) []session {
	GinkgoHelper()
	var listed []struct {
		ID string `json:"id"`
	}
	Expect(json.Unmarshal([]byte(s.mustExec("paseo", "ls", "--global", "--label", "agency-ticket="+id, "--json")), &listed)).To(Succeed())
	result := make([]session, 0, len(listed))
	for _, agent := range listed {
		var inspected session
		Expect(json.Unmarshal([]byte(s.mustExec("paseo", "inspect", agent.ID, "--json")), &inspected)).To(Succeed())
		result = append(result, inspected)
	}
	return result
}

// expectRealSessions checks that every agent ran on the configured real model.
func (s *stack) expectRealSessions(id string, count int) {
	GinkgoHelper()
	sessions := s.sessions(id)
	Expect(sessions).To(HaveLen(count))
	for _, agent := range sessions {
		Expect(agent.Provider).To(Equal("opencode"))
		Expect(agent.Model).To(Equal(cfg.Model))
	}
}

// collect saves what a person needs to judge a run of a non-deterministic
// agent: tickets, reviews, agent transcripts, Git history and service logs.
// It runs for passing specs too; transcripts show how the model behaved.
func (s *stack) collect() {
	save := func(name, content string) {
		_ = os.WriteFile(filepath.Join(s.artifacts, name), []byte(content), 0o600)
	}
	run := func(args ...string) string {
		code, reader, err := s.paseo.Exec(context.Background(), args, tc_exec.Multiplexed())
		if err != nil {
			return err.Error()
		}
		output, _ := io.ReadAll(reader)
		if code != 0 {
			return fmt.Sprintf("exit %d\n%s", code, output)
		}
		return string(output)
	}
	report := CurrentSpecReport()
	save("result.txt", fmt.Sprintf("%s\nstate: %s\nduration: %s\nmodel: %s\n%s\n", report.FullText(), report.State, report.RunTime.Round(time.Second), cfg.Model, report.Failure.Message))
	for _, id := range s.tickets {
		save("ticket-"+id+".json", run("agency", "ticket", "show", id, "-o", "json"))
		save("ticket-"+id+"-reviews.json", run("node", "--input-type=module", "-e", `const r = await fetch(process.env.AGENCY_SERVER + "/api/v1/tickets/" + process.argv[1] + "/reviews", {headers:{authorization:"Bearer "+process.env.AGENCY_TOKEN}}); console.log(await r.text());`, id))
	}
	var agents []struct {
		ID string `json:"id"`
	}
	if json.Unmarshal([]byte(run("paseo", "ls", "--global", "--all", "--json")), &agents) == nil {
		for _, agent := range agents {
			save("agent-"+agent.ID+".json", run("paseo", "inspect", agent.ID, "--json"))
			save("agent-"+agent.ID+".log", run("paseo", "logs", agent.ID))
		}
	}
	save("git.txt", run("git", "-C", projectPath, "log", "--all", "--stat", "--format=fuller"))
	for name, container := range map[string]testcontainers.Container{"paseo.log": s.paseo, "agency.log": s.agency} {
		if logs, err := container.Logs(context.Background()); err == nil {
			data, _ := io.ReadAll(logs)
			_ = logs.Close()
			save(name, string(data))
		}
	}
	GinkgoWriter.Printf("artifacts: %s\n", s.artifacts)
}
