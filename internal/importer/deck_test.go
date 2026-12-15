package importer

import (
	"context"
	"path/filepath"
	"reflect"
	"sort"
	"testing"

	"github.com/OmitNomis/cli-kanji/internal/store"
)

func TestParseDeck(t *testing.T) {
	lines, err := ParseDeck("# a comment\n## posts: from listings\n開発\n\n要件\tようけん\n## rare: now and then\n切り分け\tきりわけ, きりわけ\tisolating a fault\n")
	if err != nil {
		t.Fatalf("ParseDeck: %v", err)
	}
	want := []DeckLine{
		{Section: "posts", Surface: "開発"},
		{Section: "posts", Surface: "要件", Readings: []string{"ようけん"}},
		{Section: "rare", Surface: "切り分け", Readings: []string{"きりわけ", "きりわけ"}, Gloss: "isolating a fault"},
	}
	if !reflect.DeepEqual(lines, want) {
		t.Fatalf("ParseDeck =\n%+v\nwant\n%+v", lines, want)
	}

	if _, err := ParseDeck("切り分け\t\tno reading\n"); err == nil {
		t.Error("a gloss with no reading should be refused")
	}
}

// ApplyDecks reuses items that exist, makes them for words below the build's
// tier, makes custom ones for words JMdict lacks, and leaves out single kanji.
func TestApplyDecks(t *testing.T) {
	ctx := context.Background()
	st, err := store.OpenDict(ctx, filepath.Join(t.TempDir(), "dict.db"))
	if err != nil {
		t.Fatalf("OpenDict: %v", err)
	}
	defer st.Close()
	db := st.DB()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}

	for _, k := range []struct {
		lit   string
		grade int
	}{{"開", 3}, {"発", 3}, {"実", 3}, {"装", 6}, {"見", 1}, {"積", 4}, {"切", 2}, {"分", 2}} {
		exec(`INSERT INTO kanji (id, literal, grade, stroke_count) VALUES (?, ?, ?, 4)`, int64([]rune(k.lit)[0]), k.lit, k.grade)
	}
	exec(`INSERT INTO item (key, kind, ref_id, prompt, answers, normalized, hint, gloss, grade, max_grade, kanji_count, common, sort_key)
		VALUES ('w:1', 'word', 1, '開発', 'かいはつ', 'かいはつ', 'かいはつ', 'development', 0, 3, 2, 2, 1000)`)
	words := []struct {
		id                     int64
		surface, alts, reading string
		common                 int
	}{
		{1, "開発", "", "かいはつ", 2},
		{2, "実装", "", "じっそう", 0},
		{3, "見積もり", "見積", "みつもり", 2},
	}
	for _, w := range words {
		exec(`INSERT INTO word (id, surface, alt_surfaces, reading, glosses, common, freq_rank) VALUES (?, ?, ?, ?, 'gloss', ?, 30)`,
			w.id, w.surface, w.alts, w.reading, w.common)
		exec(`INSERT INTO word_reading (word_id, reading) VALUES (?, ?)`, w.id, w.reading)
	}

	deck := "## posts: x\n開発\n実装\n見積\n見\n誰も知らない\n## work: y\n切り分け\tきりわけ\tisolating a fault\n実装\n"
	stats, err := ApplyDecks(ctx, db, map[string]string{"work": deck}, nil)
	if err != nil {
		t.Fatalf("ApplyDecks: %v", err)
	}

	if stats.Words != 4 || stats.NewItems != 3 || stats.Custom != 1 || stats.Skipped != 1 || stats.Duplicates != 1 {
		t.Errorf("stats = %+v, want 4 words, 3 new items (1 custom), 1 skipped, 1 duplicate", stats)
	}
	if !reflect.DeepEqual(stats.Unresolved, []string{"誰も知らない"}) {
		t.Errorf("unresolved = %v, want just 誰も知らない", stats.Unresolved)
	}

	rows, err := db.QueryContext(ctx, `SELECT d.item_key, i.prompt, i.answers, d.section FROM deck_item d JOIN item i ON i.key = d.item_key ORDER BY d.rank`)
	if err != nil {
		t.Fatalf("query deck: %v", err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var key, prompt, answers, section string
		if err := rows.Scan(&key, &prompt, &answers, &section); err != nil {
			t.Fatal(err)
		}
		got = append(got, key+" "+prompt+" "+answers+" "+section)
	}
	want := []string{
		"w:1 開発 かいはつ posts",
		"w:2 実装 じっそう posts",
		"w:3 見積もり みつもり posts",
		"w:x:切り分け 切り分け きりわけ work",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("deck =\n%v\nwant\n%v", got, want)
	}

	// Applying again replaces the deck rather than adding to it.
	if _, err := ApplyDecks(ctx, db, map[string]string{"work": "開発\n"}, nil); err != nil {
		t.Fatalf("ApplyDecks again: %v", err)
	}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM deck_item`).Scan(&n); err != nil || n != 1 {
		t.Errorf("deck after reapplying has %d words (%v), want 1", n, err)
	}
}

// The shipped decks parse, and none of their lines is a bare single kanji.
func TestBuiltinDecksParse(t *testing.T) {
	decks, err := BuiltinDecks()
	if err != nil {
		t.Fatalf("BuiltinDecks: %v", err)
	}
	var names []string
	for name, text := range decks {
		names = append(names, name)
		lines, err := ParseDeck(text)
		if err != nil {
			t.Errorf("deck %s: %v", name, err)
		}
		if len(lines) == 0 {
			t.Errorf("deck %s is empty", name)
		}
	}
	sort.Strings(names)
	if !reflect.DeepEqual(names, []string{"work"}) {
		t.Errorf("decks = %v, want [work]", names)
	}
}
