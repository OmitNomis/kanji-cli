package store

import (
	"context"
	"fmt"
	"time"
)

// Spreading a backlog.
//
// Skip reviews for a week and the queue does not wait: everything that came
// due is due at once, a thousand cards that nobody sits down to. Spreading
// keeps a handful due now and deals the rest out over the coming days. Only
// due times move. Levels, streaks and the answer log stay as they are, so
// nothing is counted wrong and nothing is lost.

// SpreadKeep is how many of the backlog stay due now: enough to start on
// straight away, not enough to put anyone off.
const SpreadKeep = 3

// SpreadPerDay is the daily share a plan aims for when no day count is given.
const SpreadPerDay = 60

// The cards of a day are spaced out from 08:00 over about thirteen hours, so
// they trickle in like ordinary reviews instead of landing in one heap.
const (
	spreadStart = 8 * time.Hour
	spreadSpan  = 13 * time.Hour
)

// BacklogCard is one overdue card as far as spreading cares.
type BacklogCard struct {
	Key   string
	Level int
	Due   time.Time
}

// SpreadMove is a card and the time it moves to.
type SpreadMove struct {
	BacklogCard
	To time.Time
}

// SpreadPlan says what a spread would do.
type SpreadPlan struct {
	Keep   []BacklogCard // stay due now
	Moves  []SpreadMove  // in the order they were dealt
	Days   int           // days the moves cover
	PerDay int           // the most cards any one day gets
	First  time.Time     // the earliest time a moved card lands
	Last   time.Time     // the latest
}

// Backlog returns everything due at now, weakest level first and, within a
// level, the longest overdue first. That is the order a spread deals in.
func (s *Store) Backlog(ctx context.Context, now time.Time) ([]BacklogCard, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT item_key, level, due_at FROM review
		WHERE due_at <= ?
		ORDER BY level, due_at, item_key`, now.Unix())
	if err != nil {
		return nil, fmt.Errorf("query backlog: %w", err)
	}
	defer rows.Close()

	var out []BacklogCard
	for rows.Next() {
		var c BacklogCard
		var due int64
		if err := rows.Scan(&c.Key, &c.Level, &due); err != nil {
			return nil, fmt.Errorf("scan backlog: %w", err)
		}
		c.Due = time.Unix(due, 0)
		out = append(out, c)
	}
	return out, rows.Err()
}

// PlanSpread decides where a backlog goes. The first SpreadKeep cards stay due;
// the rest are dealt round-robin over days, starting tomorrow, so every day
// gets the same mix of levels and the weakest cards of each day come first.
// days <= 0 picks enough days for about SpreadPerDay a day.
//
// It is a pure function of its arguments: the dates come from now, in now's
// location.
func PlanSpread(backlog []BacklogCard, now time.Time, days int) SpreadPlan {
	keep := min(SpreadKeep, len(backlog))
	plan := SpreadPlan{Keep: backlog[:keep]}
	rest := backlog[keep:]
	if len(rest) == 0 {
		return plan
	}

	if days <= 0 {
		days = ceilDiv(len(rest), SpreadPerDay)
	}
	days = min(days, len(rest))
	perDay := ceilDiv(len(rest), days)

	// Whole minutes between cards, rounded up so a full day still starts at
	// 08:00 and ends near 21:00 rather than running past it by a rounding error
	// per card.
	step := time.Duration(ceilDiv(int(spreadSpan/time.Minute), perDay)) * time.Minute

	y, m, d := now.Date()
	loc := now.Location()
	for i, c := range rest {
		day, slot := i%days, i/days
		// time.Date rather than adding 24h, so a day stays a calendar day
		// across a clock change.
		midnight := time.Date(y, m, d+1+day, 0, 0, 0, 0, loc)
		to := midnight.Add(spreadStart + time.Duration(slot)*step)
		plan.Moves = append(plan.Moves, SpreadMove{BacklogCard: c, To: to})
		if plan.First.IsZero() || to.Before(plan.First) {
			plan.First = to
		}
		if to.After(plan.Last) {
			plan.Last = to
		}
	}
	plan.Days = days
	plan.PerDay = perDay
	return plan
}

// ApplySpread moves the cards of a plan. A card whose due time has changed
// since the plan was made -- answered in the bot meanwhile -- is left alone.
// It returns how many cards moved.
func (s *Store) ApplySpread(ctx context.Context, moves []SpreadMove) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin spread: %w", err)
	}
	defer tx.Rollback()

	stmt, err := tx.PrepareContext(ctx, `UPDATE review SET due_at = ? WHERE item_key = ? AND due_at = ?`)
	if err != nil {
		return 0, fmt.Errorf("prepare spread: %w", err)
	}
	defer stmt.Close()

	moved := 0
	for _, mv := range moves {
		res, err := stmt.ExecContext(ctx, mv.To.Unix(), mv.Key, mv.Due.Unix())
		if err != nil {
			return 0, fmt.Errorf("move %s: %w", mv.Key, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("move %s: %w", mv.Key, err)
		}
		moved += int(n)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit spread: %w", err)
	}
	return moved, nil
}

// BackupProgress writes a consistent copy of the progress database next to it
// and returns its path. VACUUM INTO reads through the WAL, so the copy is
// whole even while the bot has the file open.
func (s *Store) BackupProgress(ctx context.Context, now time.Time, label string) (string, error) {
	path := s.progPath + ".bak-" + now.Format("20060102-150405") + "-" + label
	if _, err := s.db.ExecContext(ctx, `VACUUM main INTO ?`, path); err != nil {
		return "", fmt.Errorf("back up progress to %s: %w", path, err)
	}
	return path, nil
}

// SpreadSpan words the days a plan covers for the two front-ends: "to 12-15"
// for one day, "over 20 days, 12-15 to 01-03" for more.
func SpreadSpan(p SpreadPlan) string {
	if p.Days == 1 {
		return "to " + p.First.Format("01-02")
	}
	return fmt.Sprintf("over %d days, %s to %s", p.Days, p.First.Format("01-02"), p.Last.Format("01-02"))
}

func ceilDiv(a, b int) int { return (a + b - 1) / b }
