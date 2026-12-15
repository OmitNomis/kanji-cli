package review

import (
	"context"
	"testing"
	"time"

	"github.com/OmitNomis/cli-kanji/internal/store"
)

func addToDeck(t *testing.T, s *store.Store, keys ...string) {
	t.Helper()
	// Written through the attachment, which the tests' store can do.
	for i, k := range keys {
		exec(t, s.DB(), `INSERT INTO `+store.DictAlias+`.deck_item (deck, item_key, rank, section) VALUES ('work', ?, ?, '')`, k, i)
	}
}

func answerAll(t *testing.T, sess *Session, readings ...string) {
	t.Helper()
	for _, r := range readings {
		if _, err := sess.Answer(context.Background(), r, time.Second, now); err != nil {
			t.Fatalf("Answer %s: %v", r, err)
		}
	}
}

func deckConfig(newDeck int) Config {
	cfg := testConfig()
	cfg.Selection.Deck = store.WorkDeck
	cfg.NewDeck = newDeck
	return cfg
}

// A deck session teaches the deck's words whether or not their kanji have
// been met, and nothing else: no kanji, whatever the kanji budget says.
func TestDeckIgnoresGateAndKanji(t *testing.T) {
	ctx := context.Background()
	s := fixture(t)
	addToDeck(t, s, "w:2")

	sess, err := Begin(ctx, s, exact, deckConfig(5), now)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	got := promptsOf(queueOf(sess))
	if len(got) != 1 || got[0] != "日本語" {
		t.Fatalf("deck queue = %v, want just 日本語, gated or not", got)
	}
}

// The deck's budget and the ordinary one are counted apart, even when a word
// is in both: what one kind of session introduces does not use up the other's.
func TestDeckBudgetIsSeparate(t *testing.T) {
	ctx := context.Background()
	s := fixture(t)
	addToDeck(t, s, "w:1", "w:2")

	// 日 and 本 learned, so 日本 is past the gate for an ordinary session.
	kanji, err := Begin(ctx, s, exact, testConfig(), now)
	if err != nil {
		t.Fatalf("Begin kanji: %v", err)
	}
	answerAll(t, kanji, "nichi", "hon")

	// An ordinary session introduces 日本, which is also a deck word.
	cfg := testConfig()
	cfg.NewKanji = 0
	cfg.NewWords = 1
	normal, err := Begin(ctx, s, exact, cfg, now)
	if err != nil {
		t.Fatalf("Begin normal: %v", err)
	}
	if got := promptsOf(queueOf(normal)); len(got) != 1 || got[0] != "日本" {
		t.Fatalf("ordinary queue = %v, want 日本", got)
	}
	answerAll(t, normal, "nihon")

	// The deck's own budget is untouched by that.
	deck, err := Begin(ctx, s, exact, deckConfig(1), now)
	if err != nil {
		t.Fatalf("Begin deck: %v", err)
	}
	if got := promptsOf(queueOf(deck)); len(got) != 1 || got[0] != "日本語" {
		t.Fatalf("deck queue = %v, want 日本語", got)
	}
	answerAll(t, deck, "nihongo")

	if n, err := s.DeckIntrosSince(ctx, store.WorkDeck, now.Add(-time.Hour)); err != nil || n != 1 {
		t.Errorf("deck introductions = %d (%v), want 1: only the deck session's", n, err)
	}

	// And the deck word introduced by the deck does not count against the
	// ordinary budget: a second ordinary word would still be allowed.
	cfg.NewWords = 2
	k, w, err := s.IntroducedSince(ctx, now.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if k != 2 || w != 2 {
		t.Fatalf("introduced = %d kanji, %d words; want 2 and 2", k, w)
	}
	deckToday, _ := s.DeckIntrosSince(ctx, "", now.Add(-time.Hour))
	if ordinary := w - deckToday; ordinary != 1 {
		t.Errorf("ordinary words today = %d, want 1", ordinary)
	}
}

// Reviews in a deck session are the deck's only, and taking back a deck
// word's first answer takes back its introduction too.
func TestDeckReviewsAndUndo(t *testing.T) {
	ctx := context.Background()
	s := fixture(t)
	addToDeck(t, s, "w:2")

	kanji, err := Begin(ctx, s, exact, testConfig(), now)
	if err != nil {
		t.Fatalf("Begin kanji: %v", err)
	}
	answerAll(t, kanji, "nichi", "hon", "go")

	deck, err := Begin(ctx, s, exact, deckConfig(1), now)
	if err != nil {
		t.Fatalf("Begin deck: %v", err)
	}
	answerAll(t, deck, "wrong")
	if _, err := deck.Undo(ctx); err != nil {
		t.Fatalf("Undo: %v", err)
	}
	if n, _ := s.DeckIntrosSince(ctx, store.WorkDeck, now.Add(-time.Hour)); n != 0 {
		t.Errorf("deck introductions after undo = %d, want 0", n)
	}
	answerAll(t, deck, "nihongo")

	cfg := deckConfig(0)
	cfg.Pace = Cram
	cram, err := Begin(ctx, s, exact, cfg, now)
	if err != nil {
		t.Fatalf("Begin cram: %v", err)
	}
	if got := promptsOf(queueOf(cram)); len(got) != 1 || got[0] != "日本語" {
		t.Fatalf("deck cram = %v, want only 日本語, not the kanji", got)
	}
}

func TestDeckMissingIsAnError(t *testing.T) {
	cfg := testConfig()
	cfg.Selection.Deck = "nope"
	if _, err := Begin(context.Background(), fixture(t), exact, cfg, now); err == nil {
		t.Fatal("a session on a deck the dictionary lacks should fail")
	}
}
