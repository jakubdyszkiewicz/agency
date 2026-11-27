//go:build e2e

package e2e_test

import (
	"agency/internal/api"
	"encoding/json"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestE2E(t *testing.T) { RegisterFailHandler(Fail); RunSpecs(t, "Agency real-agent E2E suite") }

var _ = BeforeSuite(loadConfig)

// These specs drive real agents. They assert outcomes Agency and Git record
// (stages, statuses, sessions, committed files), never the model's wording, and
// leave transcripts in the artifacts directory for a person to judge.
var _ = Describe("Agency with real agents", func() {
	var s *stack
	BeforeEach(func() { s = startStack() })

	It("completes a single-stage ticket", Label("smoke"), func() {
		s.apply("single-stage.yaml")
		id := s.createTicket("feature", "Say hello", `Create a file hello.txt that contains exactly one line: hello from Agency`)
		receipt := s.dispatch(id)
		s.await(id, "the ticket to finish", done)
		Expect(s.file(receipt.Workspace.Branch, "hello.txt")).To(Equal("hello from Agency\n"))
		s.expectRealSessions(id, 1)
	})

	It("fixes its work after a failing command check", Label("checks"), func() {
		// The check lives outside the repository and demands something the
		// ticket does not mention, so the agent must learn it from the failure.
		Expect(s.paseo.CopyToContainer(s.ctx, []byte(checkChangelog), "/opt/e2e/check-changelog.sh", 0o755)).To(Succeed())
		s.apply("checked.yaml")
		id := s.createTicket("feature", "Changelog for 1.2.0", `Add a CHANGELOG.md with an entry for version 1.2.0 that says "Added greetings".`)
		receipt := s.dispatch(id)
		s.await(id, "the ticket to pass its check and finish", done)
		Expect(s.file(receipt.Workspace.Branch, "CHANGELOG.md")).To(ContainSubstring("Release-Train: aurora"))
		runs := strings.Fields(s.mustExec("cat", "/tmp/check-changelog.log"))
		Expect(runs).To(ContainElement("fail"), "the agent should have hit the failing check at least once")
		Expect(runs[len(runs)-1]).To(Equal("pass"))
	})

	It("hands off to a tester and finishes after human acceptance", Label("handoff", "gate"), func() {
		s.apply("handoff.yaml")
		id := s.createTicket("feature", "Greeting script", `Add an executable POSIX shell script greet.sh. "sh greet.sh NAME" prints "Hello, NAME!" followed by a newline.`)
		receipt := s.dispatch(id)
		gated := s.await(id, "the tester to request acceptance", func(t api.Ticket) bool {
			return t.Status == api.TicketStatusAwaitingGate && t.HumanGates != nil && len(*t.HumanGates) == 1
		})
		Expect(gated.Stage).To(HaveValue(Equal("testing")))
		Expect(gated.Agent.Name).To(HaveValue(Equal("tester")))
		Expect(gated.Agents).To(HaveValue(HaveLen(2)))
		Expect(s.mustExec("sh", "-c", `cd "$0" && sh greet.sh World`, receipt.Workspace.Directory)).To(Equal("Hello, World!\n"))
		s.agencyCLI("ticket", "accept", id, "--approval", (*gated.HumanGates)[0].Id)
		s.await(id, "the tester to finish after acceptance", done)
		s.expectRealSessions(id, 2)
	})

	It("asks the admin a question and uses the answer", Label("question"), func() {
		s.apply("single-stage.yaml")
		id := s.createTicket("feature", "Record the codename", `Create a file CODENAME that contains only the release codename on one line. The codename is not written anywhere in the repository; only the admin knows it, so ask the admin through Agency before you write the file.`)
		receipt := s.dispatch(id)
		asked := s.await(id, "the agent to ask the admin", func(t api.Ticket) bool {
			// Without a running lead, Agency escalates the question to the admin at once.
			return t.Question != nil && (t.Question.Status == api.TicketQuestionStatusOpen || t.Question.Status == api.TicketQuestionStatusEscalated)
		})
		s.agencyCLI("ticket", "question", "answer", id, asked.Question.Label, "-m", "The codename is bluefin.")
		s.await(id, "the agent to finish with the answer", done)
		Expect(s.file(receipt.Workspace.Branch, "CODENAME")).To(MatchRegexp(`^\s*bluefin\s*$`))
	})

	It("asks each stage agent once for a retro after the ticket is done", Label("retro"), func() {
		s.apply("retro.yaml")
		id := s.createTicket("feature", "Greeting script", `Add an executable POSIX shell script greet.sh. "sh greet.sh NAME" prints "Hello, NAME!" followed by a newline.`)
		s.dispatch(id)
		s.await(id, "the tester to finish", done)
		// The stage prompts never mention retros: the agents act on Agency's request.
		var retros []api.TicketRetro
		Eventually(func() int {
			Expect(json.Unmarshal([]byte(s.agencyCLI("ticket", "retro", "list", id, "-o", "json")), &retros)).To(Succeed())
			return len(retros)
		}, cfg.Timeout, 5*time.Second).Should(BeNumerically(">=", 2))
		names := map[string]int{}
		for _, r := range retros {
			Expect(r.Stage).To(Equal("done"))
			Expect(r.AgentName).NotTo(BeNil())
			names[*r.AgentName]++
		}
		Expect(names).To(And(HaveKey("developer"), HaveKey("tester")))
		// Each stage agent session submits exactly one retro.
		Expect(names["developer"]).To(Equal(1))
		Expect(names["tester"]).To(Equal(1))
		requests := s.ticket(id).RetroRequests
		Expect(requests).NotTo(BeNil())
		Expect(*requests).To(HaveLen(2))
		for _, r := range *requests {
			Expect(r.Status).To(Equal(api.RetroRequestStatusSent))
		}
	})

	It("passes an agent review before advancing", Label("review"), func() {
		s.apply("review.yaml")
		id := s.createTicket("feature", "Sum script", `Add a POSIX shell script add.sh. "sh add.sh A B" prints the sum of the integers A and B. With any other number of arguments it prints "usage: add.sh A B" to stderr and exits with status 2.`)
		receipt := s.dispatch(id)
		s.await(id, "the review to approve and the ticket to finish", done)
		var reviews api.ReviewList
		Expect(json.Unmarshal([]byte(s.mustExec("node", "--input-type=module", "-e", `const r = await fetch(process.env.AGENCY_SERVER + "/api/v1/tickets/" + process.argv[1] + "/reviews", {headers:{authorization:"Bearer "+process.env.AGENCY_TOKEN}}); if (!r.ok) process.exit(1); console.log(await r.text());`, id)), &reviews)).To(Succeed())
		Expect(reviews).NotTo(BeEmpty())
		Expect(reviews[len(reviews)-1].Status).To(Equal(api.ReviewStatusApproved))
		Expect(s.mustExec("sh", "-c", `cd "$0" && sh add.sh 2 40`, receipt.Workspace.Directory)).To(Equal("42\n"))
		code, _ := s.exec("sh", "-c", `cd "$0" && sh add.sh 1`, receipt.Workspace.Directory)
		Expect(code).To(Equal(2))
		s.expectRealSessions(id, 2)
	})
})

func done(t api.Ticket) bool { return t.Status == api.TicketStatusDone }

// checkChangelog demands an arbitrary trailer no model would guess and records
// every run outside the worktree, so the spec can tell that the agent recovered
// from a failure.
const checkChangelog = `#!/bin/sh
if grep -q '^Release-Train: aurora$' CHANGELOG.md 2>/dev/null; then
  echo pass >> /tmp/check-changelog.log
  exit 0
fi
echo fail >> /tmp/check-changelog.log
echo 'CHANGELOG.md must contain the line "Release-Train: aurora" under the 1.2.0 entry.' >&2
exit 1
`
