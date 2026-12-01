// Package nusamationtest builds synthetic offline NusaMation data directories
// for migration tests. It is test support code, not production migration logic.
package nusamationtest

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

type Project struct {
	ID          string
	Name        string
	RootPaths   []string
	Pinned      bool
	CreatedAtMs int64
	UpdatedAtMs int64
}

// Write creates a clean SQLite snapshot with the schema tables the migration
// reader validates. Only project rows are populated by the helper; tests can
// open the finished DB and add rows for surfaces they own.
func Write(root string, projects []Project) error {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	db, err := sql.Open("sqlite", filepath.Join(root, "nusamation.db"))
	if err != nil {
		return err
	}
	script := `
PRAGMA user_version=14;
CREATE TABLE settings(key TEXT PRIMARY KEY,value TEXT NOT NULL,updated_at INTEGER NOT NULL);
CREATE TABLE agents(id TEXT PRIMARY KEY,name TEXT NOT NULL DEFAULT '',slug TEXT NOT NULL DEFAULT '',description TEXT NOT NULL DEFAULT '',command TEXT NOT NULL DEFAULT '',args_json TEXT NOT NULL DEFAULT '[]',env_enc TEXT NOT NULL DEFAULT '',cwd TEXT NOT NULL DEFAULT '',icon TEXT NOT NULL DEFAULT '',color TEXT NOT NULL DEFAULT '',enabled INTEGER NOT NULL DEFAULT 1,auto_start INTEGER NOT NULL DEFAULT 0,approval_policy TEXT NOT NULL DEFAULT 'ask',default_model TEXT NOT NULL DEFAULT '',models_json TEXT NOT NULL DEFAULT '[]',config_options_json TEXT NOT NULL DEFAULT '[]',capabilities_json TEXT NOT NULL DEFAULT '{}',auth_methods_json TEXT NOT NULL DEFAULT '[]',status TEXT NOT NULL DEFAULT 'unknown',last_error TEXT NOT NULL DEFAULT '',last_probe_at INTEGER NOT NULL DEFAULT 0,created_at INTEGER NOT NULL DEFAULT 0,updated_at INTEGER NOT NULL DEFAULT 0);
CREATE TABLE mcp_servers(id TEXT PRIMARY KEY,name TEXT NOT NULL DEFAULT '',transport TEXT NOT NULL DEFAULT 'stdio',command TEXT NOT NULL DEFAULT '',args_json TEXT NOT NULL DEFAULT '[]',env_enc TEXT NOT NULL DEFAULT '',url TEXT NOT NULL DEFAULT '',headers_enc TEXT NOT NULL DEFAULT '',enabled INTEGER NOT NULL DEFAULT 1,created_at INTEGER NOT NULL DEFAULT 0,updated_at INTEGER NOT NULL DEFAULT 0);
CREATE TABLE projects(id TEXT PRIMARY KEY,name TEXT NOT NULL,root_paths TEXT NOT NULL,pinned INTEGER NOT NULL DEFAULT 0,created_at INTEGER NOT NULL,updated_at INTEGER NOT NULL);
CREATE TABLE conversations(id TEXT PRIMARY KEY,title TEXT NOT NULL DEFAULT '',agent_id TEXT NOT NULL,cwd TEXT NOT NULL DEFAULT '',model TEXT NOT NULL DEFAULT '',config_options_json TEXT NOT NULL DEFAULT '[]',routing_json TEXT NOT NULL DEFAULT '{}',pinned INTEGER NOT NULL DEFAULT 0,archived INTEGER NOT NULL DEFAULT 0,plan_json TEXT NOT NULL DEFAULT '[]',usage_json TEXT NOT NULL DEFAULT '{}',metadata_json TEXT NOT NULL DEFAULT '{}',project_id TEXT NOT NULL DEFAULT '',label TEXT NOT NULL DEFAULT '',created_at INTEGER NOT NULL DEFAULT 0,updated_at INTEGER NOT NULL DEFAULT 0,last_message_at INTEGER NOT NULL DEFAULT 0);
CREATE TABLE messages(id TEXT PRIMARY KEY,conversation_id TEXT NOT NULL,seq INTEGER NOT NULL,role TEXT NOT NULL,kind TEXT NOT NULL DEFAULT 'text',text TEXT NOT NULL DEFAULT '',content_json TEXT NOT NULL DEFAULT '{}',status TEXT NOT NULL DEFAULT 'complete',channel TEXT NOT NULL DEFAULT '',external_id TEXT NOT NULL DEFAULT '',acp_message_id TEXT NOT NULL DEFAULT '',tool_call_id TEXT NOT NULL DEFAULT '',metadata_json TEXT NOT NULL DEFAULT '{}',created_at INTEGER NOT NULL DEFAULT 0,updated_at INTEGER NOT NULL DEFAULT 0);
CREATE TABLE uploads(id TEXT PRIMARY KEY,conversation_id TEXT NOT NULL DEFAULT '',message_id TEXT NOT NULL DEFAULT '',path TEXT NOT NULL,size INTEGER NOT NULL,name TEXT NOT NULL DEFAULT '',mime TEXT NOT NULL DEFAULT '',created_at INTEGER NOT NULL DEFAULT 0);
CREATE TABLE automations(id TEXT PRIMARY KEY,name TEXT NOT NULL DEFAULT '',prompt TEXT NOT NULL DEFAULT '',agent_id TEXT NOT NULL,conversation_id TEXT NOT NULL DEFAULT '',schedule TEXT NOT NULL,cron TEXT NOT NULL DEFAULT '',run_at INTEGER NOT NULL DEFAULT 0,timezone TEXT NOT NULL,session_mode TEXT NOT NULL DEFAULT '',expires_at INTEGER NOT NULL DEFAULT 0,enabled INTEGER NOT NULL DEFAULT 1,next_run_at INTEGER NOT NULL DEFAULT 0,notify_channel TEXT NOT NULL DEFAULT '',notify_target TEXT NOT NULL DEFAULT '',created_at INTEGER NOT NULL DEFAULT 0,updated_at INTEGER NOT NULL DEFAULT 0);
CREATE TABLE automation_runs(id TEXT PRIMARY KEY,automation_id TEXT NOT NULL,scheduled_at INTEGER NOT NULL DEFAULT 0,started_at INTEGER NOT NULL DEFAULT 0,ended_at INTEGER NOT NULL DEFAULT 0,conversation_id TEXT NOT NULL DEFAULT '',turn_id TEXT NOT NULL DEFAULT '',status TEXT NOT NULL,error TEXT NOT NULL DEFAULT '');
CREATE TABLE approval_rules(id TEXT PRIMARY KEY,scope TEXT NOT NULL,agent_id TEXT NOT NULL DEFAULT '',conversation_id TEXT NOT NULL DEFAULT '',tool_name TEXT NOT NULL DEFAULT '',tool_kind TEXT NOT NULL,action TEXT NOT NULL,created_at INTEGER NOT NULL DEFAULT 0);
CREATE TABLE channel_links(id TEXT PRIMARY KEY,conversation_id TEXT NOT NULL,channel TEXT NOT NULL,external_id TEXT NOT NULL DEFAULT '',thread_id TEXT NOT NULL DEFAULT '',display_name TEXT NOT NULL DEFAULT '',is_group INTEGER NOT NULL DEFAULT 0,created_at INTEGER NOT NULL DEFAULT 0);
CREATE TABLE whatsapp_messages(chat_jid TEXT NOT NULL,message_id TEXT NOT NULL,sender_jid TEXT NOT NULL DEFAULT '',sender_name TEXT NOT NULL DEFAULT '',chat_name TEXT NOT NULL DEFAULT '',timestamp_ms INTEGER NOT NULL DEFAULT 0,from_me INTEGER NOT NULL DEFAULT 0,is_group INTEGER NOT NULL DEFAULT 0,text TEXT NOT NULL DEFAULT '',raw_json TEXT NOT NULL DEFAULT '{}',is_live INTEGER NOT NULL DEFAULT 0,receipt TEXT NOT NULL DEFAULT '');
CREATE TABLE browser_history(profile TEXT NOT NULL,url TEXT NOT NULL,title TEXT NOT NULL DEFAULT '',visits INTEGER NOT NULL,visited_at INTEGER NOT NULL DEFAULT 0);
CREATE TABLE browser_credentials(id TEXT PRIMARY KEY,profile TEXT NOT NULL DEFAULT '',origin TEXT NOT NULL DEFAULT '',username TEXT NOT NULL DEFAULT '',password_enc TEXT NOT NULL,created_at INTEGER NOT NULL DEFAULT 0,updated_at INTEGER NOT NULL DEFAULT 0);
CREATE TABLE sessions(id TEXT PRIMARY KEY);
CREATE TABLE approvals(id TEXT PRIMARY KEY,status TEXT NOT NULL);
CREATE TABLE turns(id TEXT PRIMARY KEY,status TEXT NOT NULL);
`
	if _, err := db.Exec(script); err != nil {
		_ = db.Close()
		return err
	}
	for _, project := range projects {
		paths, err := json.Marshal(project.RootPaths)
		if err != nil {
			_ = db.Close()
			return err
		}
		pinned := 0
		if project.Pinned {
			pinned = 1
		}
		if _, err := db.Exec(`INSERT INTO projects(id,name,root_paths,pinned,created_at,updated_at) VALUES(?,?,?,?,?,?)`,
			project.ID, project.Name, string(paths), pinned, project.CreatedAtMs, project.UpdatedAtMs); err != nil {
			_ = db.Close()
			return err
		}
	}
	return db.Close()
}
