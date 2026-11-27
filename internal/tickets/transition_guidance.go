package tickets

import "fmt"

// TransitionGuidance tells a stage agent how to request a transition. The
// transition runs the stage's checks server-side, which can outlast an agent's
// shell tool timeout; the verification survives a killed CLI and the agent
// learns its result by repeating the request or reading the ticket.
func TransitionGuidance(id int64) string {
	return fmt.Sprintf("A transition runs the stage's checks on the server and can take several minutes. "+
		"Run `agency ticket transition %d` as a single command, not chained with other commands, as a foreground command with a shell timeout long enough for the checks, and do not change repository files while it runs. "+
		"If your shell tool stops it, the checks keep running: run `agency ticket transition %d` again to wait for the same attempt and get its result. "+
		"A 409 \"transition verification is already running\" means another request's verification of this ticket is still running: do not start other work on the ticket, wait a few minutes, then read its result under Last transition verification in `agency ticket show %d` and follow it. "+
		"Read the whole response and do not truncate it: it contains the next step and the next stage's instructions.", id, id, id)
}

// busyHint explains a 409 for a running verification.
func busyHint(id int64) error {
	return fmt.Errorf("%w; wait for it to finish, then read its result with agency ticket show %d", ErrVerificationBusy, id)
}
