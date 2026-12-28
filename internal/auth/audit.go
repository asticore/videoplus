package auth

import (
	"net/http"
	"unicode/utf8"

	"github.com/asticore/videoplus/internal/db"
	"github.com/asticore/videoplus/internal/httpx"
)

// auditKeep is how many entries the log holds before the oldest are dropped.
const auditKeep = 10000

// AuditEntry is one line of the activity log.
type AuditEntry struct {
	ID     int64  `json:"id"`
	At     int64  `json:"at"`
	Name   string `json:"name"`
	Action string `json:"action"`
	Detail string `json:"detail"`
	IP     string `json:"ip"`
}

// Audit records something that matters for security. name is who did it. A
// failure to write is ignored, so the log can never stop the action itself.
func (s *Service) Audit(r *http.Request, name, action, detail string) {
	res, err := s.db.ExecContext(r.Context(), `INSERT INTO audit_log (at, name, action, detail, ip) VALUES (?, ?, ?, ?, ?)`,
		db.Now(), short(name), action, short(detail), clientIP(r))
	if err != nil {
		return
	}
	if id, err := res.LastInsertId(); err == nil && id > auditKeep {
		s.db.ExecContext(r.Context(), `DELETE FROM audit_log WHERE id <= ?`, id-auditKeep)
	}
}

func short(v string) string {
	if utf8.RuneCountInString(v) > 100 {
		return string([]rune(v)[:100])
	}
	return v
}

func (s *Service) handleAudit(w http.ResponseWriter, r *http.Request) error {
	before := httpx.QueryInt(r, "before", 0, 0, 1<<31-1)
	rows, err := s.db.QueryContext(r.Context(), `SELECT id, at, name, action, detail, ip FROM audit_log
		WHERE ?1 = 0 OR id < ?1 ORDER BY id DESC LIMIT 100`, before)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []AuditEntry{}
	for rows.Next() {
		var e AuditEntry
		if err := rows.Scan(&e.ID, &e.At, &e.Name, &e.Action, &e.Detail, &e.IP); err != nil {
			return err
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.JSON(w, out)
}
