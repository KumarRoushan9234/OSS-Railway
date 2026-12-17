package main

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// Team accounts. Three roles:
//   admin  - everything, including server settings, GitHub, updates and the team
//   member - services: create, deploy, variables, backups, cron; not server settings or the team
//   viewer - sees everything except secret values; changes nothing
// New people join with a one-time invite link an admin creates.

const (
	roleAdmin  = "admin"
	roleMember = "member"
	roleViewer = "viewer"
	inviteTTL  = 7 * 24 * time.Hour
)

const teamSchema = `
CREATE TABLE IF NOT EXISTS invites (
  id INTEGER PRIMARY KEY,
  token_hash TEXT NOT NULL UNIQUE,
  role TEXT NOT NULL,
  created_by INTEGER NOT NULL,
  created INTEGER NOT NULL,
  expires INTEGER NOT NULL
);
`

func validRole(r string) bool { return r == roleAdmin || r == roleMember || r == roleViewer }

func (a *App) userRole(uid int64) string {
	var role string
	a.db.QueryRow(`SELECT role FROM users WHERE id = ?`, uid).Scan(&role)
	return role
}

func uidFrom(r *http.Request) int64 {
	uid, _ := r.Context().Value(ctxKey{}).(int64)
	return uid
}

// admin is for server-wide settings and the team: a signed-in browser whose account is an admin.
func (a *App) admin(next http.HandlerFunc) http.HandlerFunc {
	return a.auth(a.requireAdmin(next))
}

// adminSession is for what a stolen token must never do: change the team (which creates accounts),
// open a tunnel, or set up the GitHub App. An admin's browser only.
func (a *App) adminSession(next http.HandlerFunc) http.HandlerFunc {
	return a.authSession(a.requireAdmin(next))
}

func (a *App) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.userRole(uidFrom(r)) != roleAdmin {
			httpError(w, http.StatusForbidden, "only an admin can do this")
			return
		}
		next(w, r)
	}
}

type teamMember struct {
	ID      int64  `json:"id"`
	Email   string `json:"email"`
	Role    string `json:"role"`
	Created int64  `json:"created"`
	TwoFA   bool   `json:"two_factor"`
	You     bool   `json:"you"`
}

type inviteView struct {
	ID      int64  `json:"id"`
	Role    string `json:"role"`
	Created int64  `json:"created"`
	Expires int64  `json:"expires"`
}

// GET /api/team
func (a *App) handleTeam(w http.ResponseWriter, r *http.Request) {
	me := uidFrom(r)
	members := []teamMember{}
	rows, err := a.db.Query(`SELECT id, email, role, created, totp_secret != '' FROM users ORDER BY id`)
	if err != nil {
		serverError(w, a, err)
		return
	}
	for rows.Next() {
		var m teamMember
		rows.Scan(&m.ID, &m.Email, &m.Role, &m.Created, &m.TwoFA)
		m.You = m.ID == me
		members = append(members, m)
	}
	rows.Close()
	invites := []inviteView{}
	rows, err = a.db.Query(`SELECT id, role, created, expires FROM invites WHERE expires > ? ORDER BY id DESC`, now())
	if err == nil {
		for rows.Next() {
			var v inviteView
			rows.Scan(&v.ID, &v.Role, &v.Created, &v.Expires)
			invites = append(invites, v)
		}
		rows.Close()
	}
	writeJSON(w, map[string]any{"members": members, "invites": invites})
}

// POST /api/team/invites {role}: the link is shown once; only its hash is kept.
func (a *App) handleCreateInvite(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Role string `json:"role"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if !validRole(in.Role) {
		httpError(w, http.StatusBadRequest, "role is admin, member or viewer")
		return
	}
	token := randomToken(24)
	a.db.Exec(`DELETE FROM invites WHERE expires < ?`, now())
	if _, err := a.db.Exec(`INSERT INTO invites(token_hash, role, created_by, created, expires) VALUES(?, ?, ?, ?, ?)`,
		sha256Hex(token), in.Role, uidFrom(r), now(), time.Now().Add(inviteTTL).Unix()); err != nil {
		serverError(w, a, err)
		return
	}
	writeJSON(w, map[string]string{"link": a.publicURL(r) + "/#/join/" + token})
}

// DELETE /api/team/invites/{id}
func (a *App) handleDeleteInvite(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		httpError(w, http.StatusNotFound, "not found")
		return
	}
	a.db.Exec(`DELETE FROM invites WHERE id = ?`, id)
	w.WriteHeader(http.StatusNoContent)
}

// otherAdmins counts the admins besides uid, so the last admin can never be removed or demoted.
func (a *App) otherAdmins(uid int64) int {
	var n int
	a.db.QueryRow(`SELECT COUNT(*) FROM users WHERE role = 'admin' AND id != ?`, uid).Scan(&n)
	return n
}

// PATCH /api/team/{id} {role}
func (a *App) handleSetRole(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		httpError(w, http.StatusNotFound, "not found")
		return
	}
	var in struct {
		Role string `json:"role"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if !validRole(in.Role) {
		httpError(w, http.StatusBadRequest, "role is admin, member or viewer")
		return
	}
	current := a.userRole(id)
	if current == "" {
		httpError(w, http.StatusNotFound, "not found")
		return
	}
	if current == roleAdmin && in.Role != roleAdmin && a.otherAdmins(id) == 0 {
		httpError(w, http.StatusBadRequest, "the team needs at least one admin")
		return
	}
	a.db.Exec(`UPDATE users SET role = ? WHERE id = ?`, in.Role, id)
	a.handleTeam(w, r)
}

// DELETE /api/team/{id}: removes the account with its sessions, tokens and passkeys.
func (a *App) handleRemoveMember(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		httpError(w, http.StatusNotFound, "not found")
		return
	}
	role := a.userRole(id)
	if role == "" {
		httpError(w, http.StatusNotFound, "not found")
		return
	}
	if role == roleAdmin && a.otherAdmins(id) == 0 {
		httpError(w, http.StatusBadRequest, "the team needs at least one admin")
		return
	}
	for _, q := range []string{
		`DELETE FROM sessions WHERE user_id = ?`, `DELETE FROM api_tokens WHERE user_id = ?`, `DELETE FROM passkeys WHERE user_id = ?`,
		`DELETE FROM recovery_codes WHERE user_id = ?`, `DELETE FROM login_tokens WHERE user_id = ?`, `DELETE FROM users WHERE id = ?`,
	} {
		a.db.Exec(q, id)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *App) inviteRole(token string) (int64, string, error) {
	var id int64
	var role string
	err := a.db.QueryRow(`SELECT id, role FROM invites WHERE token_hash = ? AND expires > ?`, sha256Hex(token), now()).Scan(&id, &role)
	if errors.Is(err, sql.ErrNoRows) || len(token) > 100 {
		return 0, "", errors.New("this invite link is used up or expired; ask for a new one")
	}
	return id, role, err
}

// GET /api/join/{token}: what the invite is for, before the account is made.
func (a *App) handleInviteInfo(w http.ResponseWriter, r *http.Request) {
	if a.limiter.blocked(a.clientIP(r)) {
		httpError(w, http.StatusTooManyRequests, "too many attempts, try again later")
		return
	}
	_, role, err := a.inviteRole(r.PathValue("token"))
	if err != nil {
		a.limiter.fail(a.clientIP(r))
		httpError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, map[string]string{"role": role})
}

// POST /api/join {token, email, password}: creates the account and signs it in.
func (a *App) handleJoin(w http.ResponseWriter, r *http.Request) {
	if a.limiter.blocked(a.clientIP(r)) {
		httpError(w, http.StatusTooManyRequests, "too many attempts, try again later")
		return
	}
	var in struct {
		credentials
		Token string `json:"token"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	inviteID, role, err := a.inviteRole(in.Token)
	if err != nil {
		a.limiter.fail(a.clientIP(r))
		httpError(w, http.StatusUnauthorized, err.Error())
		return
	}
	if err := in.credentials.validate(); err != nil {
		httpError(w, http.StatusBadRequest, err.Error())
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(in.Password), 12)
	if err != nil {
		serverError(w, a, err)
		return
	}
	// Using the invite and creating the account happen together, so a link works exactly once.
	tx, err := a.db.Begin()
	if err != nil {
		serverError(w, a, err)
		return
	}
	defer tx.Rollback()
	if res, err := tx.Exec(`DELETE FROM invites WHERE id = ?`, inviteID); err != nil {
		serverError(w, a, err)
		return
	} else if n, _ := res.RowsAffected(); n != 1 {
		httpError(w, http.StatusUnauthorized, "this invite link is used up or expired; ask for a new one")
		return
	}
	res, err := tx.Exec(`INSERT INTO users(email, pass_hash, role, created) VALUES(?, ?, ?, ?)`,
		strings.ToLower(strings.TrimSpace(in.Email)), string(hash), role, now())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			httpError(w, http.StatusConflict, "an account with this email already exists")
			return
		}
		serverError(w, a, err)
		return
	}
	uid, _ := res.LastInsertId()
	if err := tx.Commit(); err != nil {
		serverError(w, a, err)
		return
	}
	a.startSession(w, r, uid)
	writeJSON(w, map[string]string{"role": role})
}
