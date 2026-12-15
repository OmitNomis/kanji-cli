package store

import (
	"context"
	"fmt"
	"time"

	"github.com/OmitNomis/cli-kanji/internal/srs"
)

// WorkDeck is the deck kanji -work and /work drill: the vocabulary of job
// listings and of work itself.
const WorkDeck = "work"

// HasDeck reports whether the dictionary carries the named deck. One built
// before decks existed has no deck table at all, which is a no, not an error.
func (s *Store) HasDeck(ctx context.Context, deck string) (bool, error) {
	has, err := s.anyDecks(ctx)
	if err != nil || !has {
		return false, err
	}
	var n int
	if err := s.db.QueryRowContext(ctx, `
		SELECT count(*) FROM (SELECT 1 FROM `+DictAlias+`.deck_item WHERE deck = ? LIMIT 1)`, deck).Scan(&n); err != nil {
		return false, fmt.Errorf("look for deck %s: %w", deck, err)
	}
	return n > 0, nil
}

// inDeck limits a query on review, aliased r, to one deck's items.
const inDeck = `r.item_key IN (SELECT item_key FROM ` + DictAlias + `.deck_item WHERE deck = ?)`

// DueIn and ScheduledIn are Due and Scheduled limited to one deck.
func (s *Store) DueIn(ctx context.Context, deck string, now time.Time, limit int) ([]Card, error) {
	return s.queue(ctx, `WHERE r.due_at <= ? AND `+inDeck, []any{now.Unix(), deck, limit})
}

func (s *Store) ScheduledIn(ctx context.Context, deck string, limit int) ([]Card, error) {
	return s.queue(ctx, `WHERE `+inDeck, []any{deck, limit})
}

// DeckKeys is the set of item keys in a deck, for filtering a list of cards
// that was not fetched through the deck.
func (s *Store) DeckKeys(ctx context.Context, deck string) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT item_key FROM `+DictAlias+`.deck_item WHERE deck = ?`, deck)
	if err != nil {
		return nil, fmt.Errorf("deck %s keys: %w", deck, err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		out[k] = true
	}
	return out, rows.Err()
}

// nextInDeck returns a deck's words not yet in the queue, in deck order.
//
// There is no kanji gate here, and no commonness tier or grade limit either:
// a deck is a list somebody chose, read as whole words, and whether its kanji
// have been met one by one is beside the point.
func (s *Store) nextInDeck(ctx context.Context, deck string, limit int) ([]Item, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+itemColumns+`
		FROM `+DictAlias+`.deck_item d
		JOIN `+DictAlias+`.item i ON i.key = d.item_key
		WHERE d.deck = ?
		  AND NOT EXISTS (SELECT 1 FROM review r WHERE r.item_key = i.key)
		ORDER BY d.rank
		LIMIT ?`, deck, limit)
	if err != nil {
		return nil, fmt.Errorf("query new words in deck %s: %w", deck, err)
	}
	defer rows.Close()
	return scanItems(rows)
}

// MarkDeckIntro records that a deck session introduced an item. Call it with
// the item's first answer; a later call for the same item changes nothing.
func (s *Store) MarkDeckIntro(ctx context.Context, key, deck string, at time.Time) error {
	if _, err := s.db.ExecContext(ctx, `
		INSERT OR IGNORE INTO deck_intro (item_key, deck, at) VALUES (?, ?, ?)`,
		key, deck, at.Unix()); err != nil {
		return fmt.Errorf("mark %s introduced by deck %s: %w", key, deck, err)
	}
	return nil
}

// DeckIntrosSince counts the items a deck session introduced since t, so a
// deck can have a daily budget of its own. An empty deck name counts every
// deck's, which is what an ordinary session leaves out of its own budget.
func (s *Store) DeckIntrosSince(ctx context.Context, deck string, t time.Time) (int, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, `
		SELECT count(*) FROM deck_intro d
		WHERE d.at >= ? AND (? = '' OR d.deck = ?)
		  AND EXISTS (SELECT 1 FROM review r WHERE r.item_key = d.item_key)`,
		t.Unix(), deck, deck).Scan(&n); err != nil {
		return 0, fmt.Errorf("count deck introductions: %w", err)
	}
	return n, nil
}

// DeckProgress is how far through a deck the queue has got.
type DeckProgress struct {
	Name       string
	Words      int // words in the deck
	InProgress int // of those, words with any review state
	Burned     int // of those, words at the top of the ladder
}

// Decks reports progress through every deck the dictionary has.
func (s *Store) Decks(ctx context.Context) ([]DeckProgress, error) {
	has, err := s.anyDecks(ctx)
	if err != nil || !has {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT d.deck, count(*), count(r.item_key), coalesce(sum(r.level >= ?), 0)
		FROM `+DictAlias+`.deck_item d
		LEFT JOIN review r ON r.item_key = d.item_key
		GROUP BY d.deck ORDER BY d.deck`, srs.MaxLevel)
	if err != nil {
		return nil, fmt.Errorf("deck progress: %w", err)
	}
	defer rows.Close()
	var out []DeckProgress
	for rows.Next() {
		var p DeckProgress
		if err := rows.Scan(&p.Name, &p.Words, &p.InProgress, &p.Burned); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) anyDecks(ctx context.Context) (bool, error) {
	var tables int
	if err := s.db.QueryRowContext(ctx, `
		SELECT count(*) FROM `+DictAlias+`.sqlite_master
		WHERE type = 'table' AND name = 'deck_item'`).Scan(&tables); err != nil {
		return false, fmt.Errorf("look for decks: %w", err)
	}
	return tables > 0, nil
}
