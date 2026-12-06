package store

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

func TestSearchFindsChatsByWord(t *testing.T) {
	st, _ := open(t)
	vulkan, _ := st.NewSession("m")
	st.AddMessage(vulkan, StoredMessage{Role: "user", Content: "my game froze"})
	st.AddMessage(vulkan, StoredMessage{Role: "assistant", Content: "the Vulkan driver crashed, so update it"})
	pizza, _ := st.NewSession("m")
	st.AddMessage(pizza, StoredMessage{Role: "user", Content: "pizza dough recipe"})

	hits, err := st.Search([]string{"crash"}, 10) // porter: crash ~ crashed
	require(t, err == nil && len(hits) == 1 && hits[0].Session.ID == vulkan, err, hits)
	require(t, strings.Contains(hits[0].Snippet, HitStart+"crashed"+HitEnd), hits[0].Snippet)
	require(t, hits[0].Session.Title == "my game froze", hits[0].Session)
	hits, _ = st.Search([]string{"vulkan", "pizza"}, 10) // words are ANDed
	require(t, len(hits) == 0, hits)
	hits, err = st.Search(nil, 10)
	require(t, err == nil && len(hits) == 0, err, hits)
}

// Several matching messages in one chat give one hit; limit caps the chats.
func TestSearchOneHitPerChat(t *testing.T) {
	st, _ := open(t)
	for range 3 {
		id, _ := st.NewSession("m")
		st.AddMessage(id, StoredMessage{Role: "user", Content: "vulkan one"})
		st.AddMessage(id, StoredMessage{Role: "assistant", Content: "vulkan two"})
	}
	hits, err := st.Search([]string{"vulkan"}, 10)
	require(t, err == nil && len(hits) == 3, err, hits)
	hits, _ = st.Search([]string{"vulkan"}, 2)
	require(t, len(hits) == 2, hits)
}

func TestSearchTakesWordsLiterally(t *testing.T) {
	st, _ := open(t)
	id, _ := st.NewSession("m")
	st.AddMessage(id, StoredMessage{Role: "user", Content: `the vulkan-1 driver said "AND" a:b x"y`})
	for _, w := range []string{`"`, "vulkan-1", "*", "AND", "NEAR(", "a:b", `x"y`, "OR", "^"} {
		_, err := st.Search([]string{w}, 10)
		require(t, err == nil, w, err)
	}
	hits, _ := st.Search([]string{"vulkan-1"}, 10)
	require(t, len(hits) == 1, hits)
}

func TestSearchIndexesChatsFromBeforeTheUpgrade(t *testing.T) {
	p := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", "file:"+p)
	require(t, err == nil, err)
	for _, m := range migrations[:2] {
		_, err := db.Exec(m)
		require(t, err == nil, err)
	}
	_, err = db.Exec(`PRAGMA user_version = 2;
		INSERT INTO sessions(id, title, model, created_at, updated_at) VALUES ('old1', 'old', 'm', 1, 1);
		INSERT INTO messages(session_id, role, content, created_at) VALUES ('old1', 'user', 'old vulkan notes', 1);`)
	require(t, err == nil, err)
	db.Close()

	st, err := Open(p)
	require(t, err == nil, err)
	defer st.Close()
	hits, err := st.Search([]string{"vulkan"}, 10)
	require(t, err == nil && len(hits) == 1 && hits[0].Session.ID == "old1", err, hits)
}

// Only the chat itself is searched: not system messages.
func TestSearchSkipsOtherRoles(t *testing.T) {
	st, _ := open(t)
	id, _ := st.NewSession("m")
	st.AddMessage(id, StoredMessage{Role: "system", Content: "vulkan"})
	hits, err := st.Search([]string{"vulkan"}, 10)
	require(t, err == nil && len(hits) == 0, err, hits)
}

// A long chat full of matches doesn't crowd every other chat out (Final review I1).
func TestSearchLongChatDoesNotHideOthers(t *testing.T) {
	st, _ := open(t)
	long, _ := st.NewSession("m")
	for range 250 {
		st.AddMessage(long, StoredMessage{Role: "user", Content: "vulkan again"})
	}
	other, _ := st.NewSession("m")
	st.AddMessage(other, StoredMessage{Role: "user", Content: "a much longer message that mentions vulkan once among many other words here"})
	hits, err := st.Search([]string{"vulkan"}, 10)
	require(t, err == nil && len(hits) == 2, err, len(hits))
}

// The TUI sidebar searches as you type: the last word may be unfinished.
func TestSearchAsYouTypeMatchesTheLastWordAsAPrefix(t *testing.T) {
	st, _ := open(t)
	py, _ := st.NewSession("m")
	st.AddMessage(py, StoredMessage{Role: "user", Content: "help with python lists"})
	hits, err := st.SearchAsYouType([]string{"pyth"}, 10)
	require(t, err == nil && len(hits) == 1 && hits[0].Session.ID == py, err, hits)
	hits, _ = st.SearchAsYouType([]string{"lis", "pyth"}, 10) // only the last word is a prefix
	require(t, len(hits) == 0, hits)
	hits, err = st.SearchAsYouType([]string{`py"*`}, 10) // still literal
	require(t, err == nil, err)
	hits, _ = st.Search([]string{"pyth"}, 10) // /search keeps whole words
	require(t, len(hits) == 0, hits)
}
