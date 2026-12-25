package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/osbits/gorgany/v2/app/core"
	"github.com/osbits/gorgany/v2/db/orm"
	err2 "github.com/osbits/gorgany/v2/err"
)

// sessionRenewalGrace is how long the identifier of a renewed session still leads to the
// session that took its place.
//
// A browser sends several requests at once, and renewing deletes the identifier all of them
// carry. The one that renews gets the new cookie. The others found no session, were given an
// anonymous one, and its cookie replaced the new one: the user was logged out by loading a
// page. The time covers requests already sent, not a client that keeps the old cookie.
const sessionRenewalGrace = time.Minute

// maxSessionSuccessions is how many renewals one lookup follows. A session renewed more often
// than that within the grace time is not one a browser is using.
const maxSessionSuccessions = 5

// The attributes that make a stored session a pointer to the one that took its place. The time
// is among them because the row's expiry does not hold: a request on another replica that still
// has the old session moves it forward.
const (
	sessionSuccessorKey      = "gorgany.session.successor"
	sessionSuccessorUntilKey = "gorgany.session.successorUntil"
)

// sessionReplacer is what a storage needs for a renewal that parallel requests survive.
type sessionReplacer interface {
	// replaceSession turns the identifier of old into another name of the session next, until
	// the given time. It is one step: it reports false, and changes nothing, when old was
	// revoked, replaced, given to another user or, in a store that counts versions, written since
	// it had the given one. Revoking either identifier afterwards revokes next, and an attribute
	// changed on old is changed on next.
	replaceSession(old core.ISession, version int64, next core.ISession, until time.Time) (bool, error)
}

// replacer returns the storage as a sessionReplacer if it is one of the framework's own.
//
// A storage of an application that embeds one of them has the method too, but may have its own
// RevokeSession, which a renewal has to call. It renews as it did before, and so does every
// other storage.
func (thiz *StandardAuthStrategy) replacer() (sessionReplacer, bool) {
	switch storage := thiz.sessionManager.(type) {
	case *DbSessionStorage:
		return storage, true
	case *MemorySession:
		return storage, true
	}
	return nil, false
}

// renewSession moves a session onto a fresh identifier because of its age or its idle time.
//
// It differs from RotateSession in that the old identifier keeps leading to the new session for
// sessionRenewalGrace. That is only right here, where nothing about the user has changed: after
// a login the old identifier has to be worthless, since somebody else may have chosen it. The
// attributes go along for the same reason: it is the same visitor, who would find the basket empty
// after half an hour away.
//
// The new session is stored first and handed out last. Whoever revokes the old one in between
// wins: the replacement is refused, and the new session is deleted before anybody knew it.
func (thiz *StandardAuthStrategy) renewSession(
	ctx context.Context, old core.ISession) (core.ISession, error) {

	replacer, ok := thiz.replacer()
	if !ok {
		return thiz.RotateSession(ctx, old)
	}

	// The request is activity. With the old stamp the new session would be due for renewal
	// itself, and a parallel request that is led to it would renew it a second time.
	identity := identityOf(old)
	identity.lastActivity = time.Now()
	// The attributes and the version of the row they are from, in one go. An attribute cleared after
	// this makes the version another one, and the renewal is left to a later request. A session in
	// memory hands its attributes over itself.
	var version int64
	if stored, ok := old.(interface {
		versionedAttributes() (AttributesMap, int64)
	}); ok {
		identity.attributes, version = stored.versionedAttributes()
	}

	next, cookie, err := thiz.sessionAfter(ctx, identity)
	if err != nil {
		return goesOn(old, err), nil
	}

	replaced, err := replacer.replaceSession(old, version, next, time.Now().Add(sessionRenewalGrace))
	if err != nil || !replaced {
		if _, revokeErr := thiz.revoke(next.GetId()); revokeErr != nil {
			err2.HandleError(fmt.Errorf(
				"session %s was not needed and could not be deleted: %w", next.GetId(), revokeErr))
		}
	}
	if err != nil {
		return goesOn(old, err), nil
	}
	if !replaced {
		// A parallel request was first, or the session was revoked or changed. The store
		// knows which: it leads to that request's session, to none, or to the old one.
		next, err = thiz.sessionManager.GetSessionById(old.GetId())
		if err != nil {
			return nil, err
		}
		if next == nil {
			return nil, fmt.Errorf(
				"session %s was already revoked, so it will not be renewed", old.GetId())
		}
		cookie = thiz.cookieFor(next)
	}

	if err := sendCookie(ctx, cookie); err != nil {
		return nil, err
	}
	return next, nil
}

// goesOn reports a renewal the store did not carry out, and returns the session as it was. It is
// still a good one, and is renewed by a later request. Without a session this request would be
// given an anonymous one, whose cookie logs the user out over one failed write.
func goesOn(old core.ISession, err error) core.ISession {
	err2.HandleError(fmt.Errorf("session %s could not be renewed and goes on: %w", old.GetId(), err))
	return old
}

func sendCookie(ctx context.Context, cookie *http.Cookie) error {
	messageContext, ok := ctx.Value(core.MessageContextKey).(core.IMessageContext)
	if !ok {
		return fmt.Errorf("ctx is not core.IMessageContext instance")
	}
	messageContext.GetCookieManager().SetCookie(cookie)
	return nil
}

// sessionIdentity is what crosses from a session onto the one that takes its place.
type sessionIdentity struct {
	userId       string
	lastActivity time.Time
	csrfToken    string
	// attributes are all the session holds, when it is only renewed.
	attributes AttributesMap
}

func identityOf(session core.ISession) sessionIdentity {
	return sessionIdentity{
		userId:       session.GetUserId(),
		lastActivity: session.GetLastActivity(),
		csrfToken:    session.GetItem(core.CSRFSessionKey),
	}
}

// sessionAfter stores a new session that has the identity of an earlier one, and returns the
// cookie that names it without sending it.
func (thiz *StandardAuthStrategy) sessionAfter(
	ctx context.Context, identity sessionIdentity) (core.ISession, *http.Cookie, error) {

	session, cookie, err := thiz.newSessionWithoutUser(ctx)
	if err != nil {
		return nil, nil, err
	}

	session.SetUserId(identity.userId)
	// Copy last activity time to maintain user activity tracking
	session.SetLastActivity(identity.lastActivity)

	setItems(session, identity.attributes)

	// newSessionWithoutUser has already minted a token for the new session; the old one
	// replaces it so that a token already in a client's hands keeps working.
	if identity.csrfToken != "" {
		session.SetItem(core.CSRFSessionKey, identity.csrfToken)
	}

	if err := thiz.sessionManager.AddSession(session); err != nil {
		if _, revokeErr := thiz.revoke(session.GetId()); revokeErr != nil {
			err2.HandleError(fmt.Errorf("session %s was abandoned and could not be deleted: %w",
				session.GetId(), revokeErr))
		}
		return nil, nil, fmt.Errorf("could not persist the rotated session: %w", err)
	}

	return session, cookie, nil
}

// setItems sets several attributes of a session that is stored right afterwards. The session of the
// framework's own database storage writes its row on every SetItem.
func setItems(session core.ISession, items AttributesMap) {
	var target interface{ SetItem(key, value string) } = session
	if stored, ok := session.(*DbSessionEntityWithMediator); ok {
		target = stored.DbSessionEntity
	}
	for key, value := range items {
		target.SetItem(key, value)
	}
}

// cookieFor builds the cookie that names session. MaxAge matches the session lifetime, so the
// browser drops the cookie at the moment the store stops honouring it.
func (thiz *StandardAuthStrategy) cookieFor(session core.ISession) *http.Cookie {
	return NewSessionCookie(
		session.GetId(),
		int(thiz.sessionManager.GetSessionLifetime().Seconds()),
		http.SameSiteLaxMode)
}

// succession returns the identifier of the session that took this one's place, and until when
// this identifier leads to it.
func (s *DbSessionEntity) succession() (string, time.Time) {
	successor := s.GetItem(sessionSuccessorKey)
	if successor == "" {
		return "", time.Time{}
	}
	until, err := strconv.ParseInt(s.GetItem(sessionSuccessorUntilKey), 10, 64)
	if err != nil {
		return successor, time.Time{}
	}
	return successor, time.Unix(until, 0)
}

// replaceSession turns the row of id into a pointer to next, if it still has version.
func (m *DbSessionMediator) replaceSession(
	id string, version int64, next core.ISession, until time.Time) (bool, error) {

	unlock := m.ids.lock(id)
	defer unlock()

	if m.isRevoked(id) {
		return false, nil
	}

	row, err := m.sessionRepo.FindById(id)
	if err != nil {
		return false, err
	}
	if row == nil || row.GetVersion() != version || row.GetUserId() != next.GetUserId() {
		return false, nil
	}
	if replaced, _ := row.succession(); replaced != "" {
		return false, nil
	}

	// Without the user id: a replica that still runs an older version of the framework sees an
	// anonymous session here, not a second one of the user's.
	row.SetUserId("")
	row.ClearItems()
	row.SetItem(sessionSuccessorKey, next.GetId())
	row.SetItem(sessionSuccessorUntilKey, strconv.FormatInt(until.Unix(), 10))
	row.SetExpiry(until)

	err = m.persist(row)
	if errors.Is(err, orm.ErrRowConflict) || errors.Is(err, orm.ErrRowGone) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	m.mu.Lock()
	delete(m.cache, id)
	m.mu.Unlock()
	return true, nil
}

func (d *DbSessionStorage) replaceSession(
	old core.ISession, version int64, next core.ISession, until time.Time) (bool, error) {

	return d.mediator.replaceSession(old.GetId(), version, next, until)
}

// passOn makes the changes to the attributes of a session that was renewed in the meantime on the
// session that took its place, and reports whether that is there. The caller holds the lock of
// session. Its identity is not passed on: a session is renewed for the user it has.
func (m *DbSessionMediator) passOn(session *DbSessionEntity, successor string) (bool, error) {
	next, err := m.GetSession(successor)
	if err != nil || next == nil || next.GetUserId() != session.GetUserId() {
		return false, err
	}
	changes := session.pendingAttributeOps()
	if len(changes) > 0 {
		for _, op := range changes {
			switch op.kind {
			case attributeOpSet:
				next.SetItem(op.key, op.value)
			case attributeOpClear:
				next.ClearItem(op.key)
			case attributeOpClearAll:
				next.ClearItems()
			}
		}
		// Locks are only ever taken from a session to its successor; see deleteRow.
		if err := m.UpdateSession(next); err != nil {
			return false, err
		}
	}
	session.settle(changes)
	return true, nil
}

// versionedSessionDelete is a repository that can delete a row only as long as it is the one
// that was read. DbSessionRepository can.
type versionedSessionDelete interface {
	deleteVersion(id string, version int64) (bool, error)
	// deletesFor returns the repository deleteVersion belongs to.
	deletesFor() ISessionRepository
}

// versionedDelete returns repository as a versionedSessionDelete, unless it only has the methods
// because it embeds one. An application's repository has its own DeleteById, which would be
// passed over, and may keep its rows somewhere else.
func versionedDelete(repository ISessionRepository) (versionedSessionDelete, bool) {
	versioned, ok := repository.(versionedSessionDelete)
	return versioned, ok && versioned.deletesFor() == repository
}

// deleteRow removes the row of id, and before it the session that took its place, if any. It
// reports whether a session was there. The caller holds the lock of id.
//
// The row is read first and deleted only if it is still the same. A renewal on another replica
// turns it into a pointer in between, and deleting that would leave the new session alive after
// a logout. A row that cannot be read is not deleted, for the same reason: the caller keeps the
// revocation as owed and tries again.
func (m *DbSessionMediator) deleteRow(id string, hop int) (bool, error) {
	live := false
	for attempt := 0; attempt <= sessionConflictRetries; attempt++ {
		row, err := m.sessionRepo.FindById(id)
		if err != nil {
			return false, err
		}

		successor := ""
		if row != nil {
			successor, _ = row.succession()
		}
		if successor != "" && hop < maxSessionSuccessions {
			// Locks are only ever taken from a session to its successor, so two of these
			// cannot wait for each other.
			deleted, err := m.deleteSession(successor, hop+1)
			if err != nil {
				return false, err
			}
			live = live || deleted
		}

		var deleted bool
		versioned, ok := versionedDelete(m.sessionRepo)
		if !ok || row == nil {
			deleted, err = m.sessionRepo.DeleteById(id)
		} else {
			deleted, err = versioned.deleteVersion(id, row.GetVersion())
		}
		if err != nil {
			return false, err
		}
		if deleted || !ok || row == nil {
			return live || (deleted && successor == ""), nil
		}
	}
	return false, fmt.Errorf("session %s changed on every attempt to delete it", id)
}

// memorySuccession is where the identifier of a renewed session leads, and until when.
type memorySuccession struct {
	id    string
	until time.Time
}

// sessionInMemory is a Session, or a session of the application's own that embeds one.
type sessionInMemory interface{ inMemory() *Session }

func (thiz *Session) inMemory() *Session { return thiz }

// replaceSession implements sessionReplacer.
func (thiz *MemorySession) replaceSession(
	old core.ISession, _ int64, next core.ISession, until time.Time) (bool, error) {

	id := old.GetId()

	thiz.mu.Lock()
	defer thiz.mu.Unlock()

	held, ok := thiz.sessions[id]
	if !ok || held.GetUserId() != next.GetUserId() {
		return false, nil
	}
	if held, ok := held.(sessionInMemory); ok {
		if next, ok := next.(sessionInMemory); ok {
			held.inMemory().handOver(next.inMemory())
		}
	}
	thiz.revokeLocked(id)
	if thiz.successions == nil {
		thiz.successions = make(map[string]memorySuccession)
	}
	thiz.successions[id] = memorySuccession{id: next.GetId(), until: until}
	return true, nil
}

// followLocked returns the identifier id stands for by now. The caller holds thiz.mu.
func (thiz *MemorySession) followLocked(id string, now time.Time) string {
	for hop := 0; hop < maxSessionSuccessions; hop++ {
		succession, ok := thiz.successions[id]
		if !ok || !succession.until.After(now) {
			break
		}
		id = succession.id
	}
	return id
}

var (
	_ sessionReplacer        = (*DbSessionStorage)(nil)
	_ sessionReplacer        = (*MemorySession)(nil)
	_ versionedSessionDelete = (*DbSessionRepository)(nil)
)
