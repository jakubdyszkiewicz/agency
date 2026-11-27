package tickets

import (
	"context"

	"agency/internal/workflow"
)

// Board is one consistent read of the applied definitions and their tickets.
type Board struct {
	Projects []workflow.Config `json:"projects"`
	Tickets  []Ticket          `json:"tickets"`
	// Leads summarizes the lead of each project that configures one.
	Leads []LeadState `json:"leads,omitempty"`
}

// ForProject keeps the part of the board that belongs to one project.
func (b Board) ForProject(project string) Board {
	out := Board{Projects: []workflow.Config{}, Tickets: []Ticket{}}
	for _, p := range b.Projects {
		if p.Metadata.Project == project {
			out.Projects = append(out.Projects, p)
		}
	}
	for _, t := range b.Tickets {
		if t.Project == project {
			out.Tickets = append(out.Tickets, t)
		}
	}
	for _, l := range b.Leads {
		if l.Project == project {
			out.Leads = append(out.Leads, l)
		}
	}
	return out
}

func (s *Store) Board(ctx context.Context) (Board, error) {
	return s.BoardWithArchived(ctx, false)
}

func (s *Store) BoardWithArchived(ctx context.Context, includeArchived bool) (Board, error) {
	board := Board{Projects: []workflow.Config{}, Tickets: []Ticket{}}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return board, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT config FROM projects ORDER BY name`)
	if err != nil {
		return board, err
	}
	byProject := map[string]workflow.Config{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			rows.Close()
			return board, err
		}
		config, err := decodeStoredProject(raw)
		if err != nil {
			rows.Close()
			return board, err
		}
		board.Projects = append(board.Projects, config)
		byProject[config.Metadata.Project] = config
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return board, err
	}
	for _, config := range board.Projects {
		state, err := leadState(ctx, tx, config.Metadata.Project)
		if err != nil {
			return board, err
		}
		if state.Configured || state.Session != nil {
			state.applyObservation(s.observe)
			board.Leads = append(board.Leads, state)
		}
	}
	filter := " WHERE t.archived_at IS NULL"
	if includeArchived {
		filter = ""
	}
	rows, err = tx.QueryContext(ctx, `SELECT `+ticketColumns+` FROM `+ticketTables+filter+` ORDER BY t.id DESC`)
	if err != nil {
		return board, err
	}
	for rows.Next() {
		ticket, err := scanTicket(rows)
		if err != nil {
			rows.Close()
			return board, err
		}
		if ticket.Project != "" {
			addGuidance(&ticket, byProject[ticket.Project])
		}
		board.Tickets = append(board.Tickets, ticket)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return board, err
	}
	running, err := runningVerifications(ctx, tx)
	if err != nil {
		return board, err
	}
	for i := range board.Tickets {
		t := &board.Tickets[i]
		if t.Project == "" {
			continue
		}
		t.Verification = running[t.ID]
		if err := loadExecution(ctx, tx, t); err != nil {
			return board, err
		}
		if err := s.attachDispatch(ctx, tx, t); err != nil {
			return board, err
		}
		t.HumanGates, err = currentGates(ctx, tx, *t, byProject[t.Project])
		if err != nil {
			return board, err
		}
		if err := attachReview(ctx, tx, t, byProject[t.Project]); err != nil {
			return board, err
		}
		if err := attachPullRequest(ctx, tx, t, byProject[t.Project]); err != nil {
			return board, err
		}
		if err := attachQuestion(ctx, tx, t, byProject[t.Project]); err != nil {
			return board, err
		}
		if err := attachRetroRequests(ctx, tx, t, false, s.retroArchiveTimeout); err != nil {
			return board, err
		}
	}
	return board, nil
}
