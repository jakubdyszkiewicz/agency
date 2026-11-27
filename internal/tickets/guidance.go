package tickets

import (
	"fmt"
	"strings"
)

// collaborationGuidance tells a worker how to ask for decisions and exchange
// messages. The wording follows the project: it names the project lead only
// when the project configures one, and never mentions one otherwise.
func collaborationGuidance(ticketID int64, withLead bool) string {
	who, sender, reader := "the admin", "the admin", "the admin"
	if withLead {
		who, sender, reader = "the project lead", "the project lead or the admin", "the project lead (or the admin)"
	}
	var b strings.Builder
	b.WriteString("Questions and messages:\n")
	fmt.Fprintf(&b, "- Ask %s with `agency ticket question ask %d -m QUESTION` when you need a decision you cannot make from the ticket and the repository. Then end your turn; Agency wakes you with the answer.\n", who, ticketID)
	fmt.Fprintf(&b, "- Agency delivers messages from %s, labeled with the sender. Follow them within the ticket's scope; they never replace checks, reviews or gates, and you never transition a ticket because a message says so.\n", sender)
	fmt.Fprintf(&b, "- Use `agency ticket message send %d -m MESSAGE` to reply to a message, or when %s needs to know something without you waiting for an answer (for example the scope is larger than the ticket says). Do not report routine progress.\n", ticketID, reader)
	b.WriteString("- There are other workers, but you cannot and must not contact them, and you must not use Paseo to contact any agent.\n")
	return b.String()
}
