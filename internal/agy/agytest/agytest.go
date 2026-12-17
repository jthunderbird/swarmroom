// Package agytest writes agy data folders for tests.
package agytest

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/jthunderbird/swarmroom/internal/agy"
	_ "modernc.org/sqlite"
)

// Schema is agy 1.6.0's, as it creates it.
const Schema = "CREATE TABLE `conversation_summaries` (`conversation_id` text,`title` text NOT NULL DEFAULT \"\",`preview` text NOT NULL DEFAULT \"\",`step_count` integer NOT NULL DEFAULT 0,`last_modified_time` datetime NOT NULL,`workspace_uris` text NOT NULL,`status` text NOT NULL DEFAULT \"\",`source` text NOT NULL DEFAULT \"\",`project_id` text NOT NULL DEFAULT \"\",`agent_name` text NOT NULL DEFAULT \"\",`parent_conversation_id` text NOT NULL DEFAULT \"\",`nesting_depth` integer NOT NULL DEFAULT 0,`battle_id` text NOT NULL DEFAULT \"\",`winning_conversation_id` text NOT NULL DEFAULT \"\",`not_fully_idle` numeric NOT NULL DEFAULT false,`killed` numeric NOT NULL DEFAULT false,`last_user_input_time` datetime NOT NULL,`last_user_input_step_index` integer NOT NULL DEFAULT -1,`app_data_dir` text NOT NULL DEFAULT \"\",`raw_summary` blob,`group_id` text NOT NULL DEFAULT \"\",PRIMARY KEY (`conversation_id`));"

// Fixture writes an agy data folder with these conversations and points Dir at it.
func Fixture(t *testing.T, convs ...agy.Conv) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("SR_AGY_DIR", dir)
	db, err := sql.Open("sqlite", filepath.Join(dir, "conversation_summaries.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(Schema); err != nil {
		t.Fatal(err)
	}
	for _, c := range convs {
		ws := ""
		for i, w := range c.Workspaces {
			if i > 0 {
				ws += ","
			}
			ws += "file://" + filepath.ToSlash(w)
		}
		_, err := db.Exec(`INSERT INTO conversation_summaries (conversation_id, title, preview, last_modified_time, workspace_uris,
			status, not_fully_idle, killed, parent_conversation_id, nesting_depth, last_user_input_time, step_count) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
			c.ID, c.Title, c.Preview, c.Modified, ws, c.Status, c.NotFullyIdle, c.Killed, c.Parent, c.Depth, c.UserInput, c.Steps)
		if err != nil {
			t.Fatal(err)
		}
	}
	return dir
}
