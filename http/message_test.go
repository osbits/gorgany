package http

import (
	"bytes"
	"context"
	"encoding/json"
	dbCore "github.com/osbits/gorgany/v2/db/sql/core"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"

	"github.com/osbits/gorgany/v2/app/core"
	"github.com/osbits/gorgany/v2/db"
	"github.com/osbits/gorgany/v2/model"
)

// Mock implementations
type MockEngineRenderer struct {
	mock.Mock
}

func (m *MockEngineRenderer) DoRender(ctx context.Context, w io.Writer, tpl string, data map[string]any) error {
	args := m.Called(ctx, w, tpl, data)
	return args.Error(0)
}

func (m *MockEngineRenderer) RegisterGlobalFunction(name string, fn interface{}) {
	m.Called(name, fn)
}

func (m *MockEngineRenderer) RegisterGlobalVariable(name string, value interface{}) {
	m.Called(name, value)
}

type MockAuthStrategy struct {
	mock.Mock
}

func (m *MockAuthStrategy) NewSessionWithoutUser(ctx context.Context) (core.ISession, error) {
	args := m.Called(ctx)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(core.ISession), args.Error(1)
}

func (m *MockAuthStrategy) Login(user core.Authenticable, ctx context.Context) (core.ISession, error) {
	args := m.Called(user, ctx)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(core.ISession), args.Error(1)
}

func (m *MockAuthStrategy) IsLoggedIn(ctx context.Context) bool {
	args := m.Called(ctx)
	return args.Bool(0)
}

func (m *MockAuthStrategy) Logout(ctx context.Context) error {
	args := m.Called(ctx)
	return args.Error(0)
}

func (m *MockAuthStrategy) CurrentUser(ctx context.Context) (core.Authenticable, error) {
	args := m.Called(ctx)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(core.Authenticable), args.Error(1)
}

func (m *MockAuthStrategy) ResolveSessionId(ctx context.Context) string {
	args := m.Called(ctx)
	return args.String(0)
}

func (m *MockAuthStrategy) IsRequestMadeWithStrategy(ctx context.Context) bool {
	args := m.Called(ctx)
	return args.Bool(0)
}

func (m *MockAuthStrategy) CurrentSession(ctx context.Context) core.ISession {
	args := m.Called(ctx)
	if args.Get(0) == nil {
		return nil
	}
	return args.Get(0).(core.ISession)
}

func (m *MockAuthStrategy) ShouldRotateSession(session core.ISession) bool {
	args := m.Called(session)
	return args.Bool(0)
}

func (m *MockAuthStrategy) RotateSession(ctx context.Context, oldSession core.ISession) (core.ISession, error) {
	args := m.Called(ctx, oldSession)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(core.ISession), args.Error(1)
}

type MockAuthContext struct {
	mock.Mock
}

func (m *MockAuthContext) ResolveAuthStrategyByContext(ctx context.Context) core.IAuthStrategy {
	args := m.Called(ctx)
	if args.Get(0) == nil {
		return nil
	}
	return args.Get(0).(core.IAuthStrategy)
}

func (m *MockAuthContext) GetAuthStrategy(names ...string) core.IAuthStrategy {
	args := m.Called(names)
	if args.Get(0) == nil {
		return nil
	}
	return args.Get(0).(core.IAuthStrategy)
}

func (m *MockAuthContext) RegisterAuthStrategy(name string, strategy core.IAuthStrategy) {
	m.Called(name, strategy)
}

func (m *MockAuthContext) Strategy(names ...string) core.IAuthStrategy {
	args := m.Called(names)
	if args.Get(0) == nil {
		return nil
	}
	return args.Get(0).(core.IAuthStrategy)
}

type MockSessionStorage struct {
	mock.Mock
}

func (m *MockSessionStorage) AddSession(session core.ISession) error {
	args := m.Called(session)
	return args.Error(0)
}

func (m *MockSessionStorage) DeleteSession(session core.ISession) error {
	args := m.Called(session)
	return args.Error(0)
}

func (m *MockSessionStorage) DeleteSessionById(id string) error {
	args := m.Called(id)
	return args.Error(0)
}

func (m *MockSessionStorage) GetSessionById(id string) (core.ISession, error) {
	args := m.Called(id)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(core.ISession), args.Error(1)
}

func (m *MockSessionStorage) GetSessionLifetime() time.Duration {
	args := m.Called()
	return args.Get(0).(time.Duration)
}

func (m *MockSessionStorage) SetSessionLifetime(duration time.Duration) {
	m.Called(duration)
}

func (m *MockSessionStorage) ClearExpiredSessions() error {
	args := m.Called()
	return args.Error(0)
}

// RevokeSession is required by core.ISessionStorage. Nothing in this package's tests revokes,
// so the default answer is "there was a session and it is gone" rather than an expectation
// every test would have to set.
func (m *MockSessionStorage) RevokeSession(id string) (bool, error) {
	return true, nil
}

func (m *MockSessionStorage) GetSessionRotationInterval() time.Duration {
	args := m.Called()
	return args.Get(0).(time.Duration)
}

func (m *MockSessionStorage) GetSessionActivityTimeout() time.Duration {
	args := m.Called()
	return args.Get(0).(time.Duration)
}

type MockSession struct {
	mock.Mock
}

func (m *MockSession) GetId() string {
	args := m.Called()
	return args.String(0)
}

func (m *MockSession) GetExpiry() time.Time {
	args := m.Called()
	return args.Get(0).(time.Time)
}

func (m *MockSession) GetUserId() string {
	args := m.Called()
	return args.String(0)
}

func (m *MockSession) SetUserId(id string) {
	m.Called(id)
}

func (m *MockSession) IsExpired() bool {
	args := m.Called()
	return args.Bool(0)
}

func (m *MockSession) SetExpiry(t time.Time) {
	m.Called(t)
}

func (m *MockSession) GetItem(key string) string {
	args := m.Called(key)
	return args.String(0)
}

func (m *MockSession) SetItem(key, value string) {
	m.Called(key, value)
}

func (m *MockSession) ClearItem(attribute string) {
	m.Called(attribute)
}

func (m *MockSession) ClearItems() {
	m.Called()
}

func (m *MockSession) GetLastActivity() time.Time {
	args := m.Called()
	return args.Get(0).(time.Time)
}

func (m *MockSession) SetLastActivity(t time.Time) {
	m.Called(t)
}

func (m *MockSession) GetCreatedAt() time.Time {
	args := m.Called()
	return args.Get(0).(time.Time)
}

type MockDBContext struct {
	mock.Mock
}

func (m *MockDBContext) Init() {
	m.Called()
}

func (m *MockDBContext) RegisterDataSource(name string, dbConnection dbCore.IDataSource) {
	m.Called(name, dbConnection)
}

func (m *MockDBContext) GetDataSource(name string) dbCore.IDataSource {
	return new(MockDBConnection)
}

type MockDBConnection struct {
	mock.Mock
}

func (thiz *MockDBConnection) NewSession() (dbCore.ISession, error) {
	return nil, nil
}

func (thiz *MockDBConnection) GetDriver() (any, error) {
	return nil, nil
}

func (thiz *MockDBConnection) Close() error {
	return nil
}

// TestHTTPRequestScope_IP. IP used to return the first X-Forwarded-For entry, else X-Real-IP,
// from any caller. It now answers under DefaultTrustedProxies, which trusts no proxy until
// one is configured.
func TestHTTPRequestScope_IP(t *testing.T) {
	previous := SetDefaultTrustedProxies(nil)
	t.Cleanup(func() { SetDefaultTrustedProxies(previous) })

	tests := []struct {
		name       string
		trusted    *TrustedProxies
		headers    map[string]string
		remoteAddr string
		expectedIP string
	}{
		{
			name:       "X-Forwarded-For with no proxy trusted",
			headers:    map[string]string{"X-Forwarded-For": "192.168.1.1, 10.0.0.1"},
			remoteAddr: "192.0.2.1:1234",
			expectedIP: "192.0.2.1",
		},
		{
			name:       "X-Real-IP with no proxy trusted",
			headers:    map[string]string{"X-Real-IP": "192.168.1.2"},
			remoteAddr: "192.0.2.1:1234",
			expectedIP: "192.0.2.1",
		},
		{
			name:       "RemoteAddr",
			remoteAddr: "192.168.1.3:8080",
			expectedIP: "192.168.1.3",
		},
		{
			name:       "X-Forwarded-For from a trusted proxy",
			trusted:    MustTrustedProxies([]string{"10.0.0.0/8"}, ForwardedForHeader),
			headers:    map[string]string{"X-Forwarded-For": "192.168.1.1, 203.0.113.9, 10.0.0.1"},
			remoteAddr: "10.0.0.2:8080",
			expectedIP: "203.0.113.9",
		},
		{
			name:       "X-Real-IP from a trusted proxy",
			trusted:    MustTrustedProxies([]string{"10.0.0.2"}, RealIPHeader),
			headers:    map[string]string{"X-Real-IP": "203.0.113.8", "X-Forwarded-For": "192.168.1.1"},
			remoteAddr: "10.0.0.2:8080",
			expectedIP: "203.0.113.8",
		},
		{
			name:       "X-Forwarded-For from a peer that is not trusted",
			trusted:    MustTrustedProxies([]string{"10.0.0.0/8"}, ForwardedForHeader),
			headers:    map[string]string{"X-Forwarded-For": "203.0.113.9"},
			remoteAddr: "198.51.100.4:8080",
			expectedIP: "198.51.100.4",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			SetDefaultTrustedProxies(tt.trusted)

			req := httptest.NewRequest("GET", "/", nil)
			for k, v := range tt.headers {
				req.Header.Set(k, v)
			}
			if tt.remoteAddr != "" {
				req.RemoteAddr = tt.remoteAddr
			}

			scope := NewHTTPRequestScope(req)
			ip := scope.IP()
			assert.Equal(t, tt.expectedIP, ip)
		})
	}
}

func TestHTTPRequestScope_FormFile(t *testing.T) {
	// Create test file
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	part, err := writer.CreateFormFile("file", "test.txt")
	assert.NoError(t, err)
	_, err = part.Write([]byte("test content"))
	assert.NoError(t, err)
	writer.Close()

	req := httptest.NewRequest("POST", "/", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())

	scope := NewHTTPRequestScope(req)
	file, err := scope.FormFile("file")
	assert.NoError(t, err)
	assert.NotNil(t, file)

	// Test reading the file
	buf := new(bytes.Buffer)
	_, err = file.Read(buf)
	assert.NoError(t, err)
	assert.Equal(t, "test content", buf.String())

	// Test writing to public storage
	written, err := file.Write("test", bytes.NewReader([]byte("test content")))
	assert.NoError(t, err)
	assert.Greater(t, written, int64(0))

	// Verify file exists in public storage
	assert.True(t, file.IsExists())

	// Cleanup
	err = file.Close()
	assert.NoError(t, err)

	// Close releases the temp copy, not the published file. This used to assert the
	// opposite — that IsExists went false — which is exactly what made a request-scoped
	// cleanup impossible: Close resolved its target through the public path as soon as
	// Write had set one, so releasing an upload deleted the copy the handler had just
	// stored. See MultipartFile.Close.
	assert.True(t, file.IsExists(), "Close must leave the published file alone")
	assert.NoError(t, file.Delete())
}

func TestMessage_RedirectWithFlash(t *testing.T) {
	// Setup
	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/", nil)

	mockSession := new(MockSession)
	mockDBContext := new(MockDBContext)
	mockDBConnection := new(MockDBConnection)
	mockAuthContext := new(MockAuthContext)
	mockSessionStorage := new(MockSessionStorage)
	mockAuthStrategy := new(MockAuthStrategy)

	// Setup DB context
	db.SetDBContext(mockDBContext)
	mockDBContext.On("GetDataSource", core.DefaultKeyInRegistrar).Return(mockDBConnection)
	mockDBConnection.On("WithContext", mock.Anything).Return(mockDBConnection)

	// Setup auth context and strategy
	mockAuthContext.On("ResolveAuthStrategyByContext", mock.Anything).Return(mockAuthStrategy)

	// Setup auth strategy
	mockAuthStrategy.On("CurrentSession", mock.Anything).Return(mockSession)

	// Setup session
	mockSession.On("SetItem", core.OneTimeSessionAttributeKey, mock.Anything).Return()

	msg := &Message{
		writer:         w,
		request:        req,
		authContext:    mockAuthContext,
		sessionStorage: mockSessionStorage,
	}
	msg.Init()

	// Test data
	flashData := map[string]interface{}{
		"message": "Test message",
		"type":    "success",
	}

	// Execute
	msg.RedirectWithFlash("/redirect", http.StatusFound, flashData)

	// Verify
	assert.Equal(t, http.StatusFound, w.Code)
	assert.Equal(t, "/redirect", w.Header().Get("Location"))

	// Verify flash data was set
	var oneTimeParams model.OneTimeParams
	flashJSON := mockSession.Calls[len(mockSession.Calls)-1].Arguments[1].(string)
	err := json.Unmarshal([]byte(flashJSON), &oneTimeParams)
	assert.NoError(t, err)
	assert.True(t, oneTimeParams.Start)
	assert.Equal(t, "Test message", oneTimeParams.Values["message"])
	assert.Equal(t, "success", oneTimeParams.Values["type"])

	// Verify all mock expectations were met
	mockSession.AssertExpectations(t)
	mockAuthContext.AssertExpectations(t)
	mockAuthStrategy.AssertExpectations(t)
	mockSessionStorage.AssertExpectations(t)
}

func TestHTTPResponseScope_JSON(t *testing.T) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/", nil)
	scope := NewHTTPResponseScope(w, r)

	testData := map[string]string{
		"key": "value",
	}

	scope.JSON(testData, http.StatusOK)

	assert.Equal(t, "application/json; charset=utf-8", w.Header().Get("Content-Type"))
	assert.Equal(t, http.StatusOK, w.Code)

	var response map[string]string
	err := json.Unmarshal(w.Body.Bytes(), &response)
	assert.NoError(t, err)
	assert.Equal(t, "value", response["key"])
}

func TestHTTPResponseScope_Text(t *testing.T) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/", nil)
	scope := NewHTTPResponseScope(w, r)

	scope.Text("Hello, World!", http.StatusOK)

	assert.Equal(t, "text/plain; charset=utf-8", w.Header().Get("Content-Type"))
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "Hello, World!", w.Body.String())
}

func TestMessage_Init(t *testing.T) {
	// Setup mocks
	mockDBContext := new(MockDBContext)
	mockDBConnection := new(MockDBConnection)
	mockViewEngine := new(MockEngineRenderer)
	mockAuthContext := new(MockAuthContext)
	mockSessionStorage := new(MockSessionStorage)
	mockAuthStrategy := new(MockAuthStrategy)
	mockSession := new(MockSession)

	// Setup DB context - must be done before creating Message instance
	db.SetDBContext(mockDBContext)
	mockDBContext.On("GetDataSource", core.DefaultKeyInRegistrar).Return(mockDBConnection)
	mockDBConnection.On("WithContext", mock.Anything).Return(mockDBConnection)

	// Setup auth context and strategy
	mockAuthContext.On("ResolveAuthStrategyByContext", mock.Anything).Return(mockAuthStrategy)

	// Setup auth strategy
	mockAuthStrategy.On("CurrentSession", mock.Anything).Return(mockSession)

	// Create test request and response
	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/", nil)

	// Create message instance
	msg := &Message{
		writer:         w,
		request:        req,
		viewEngine:     mockViewEngine,
		authContext:    mockAuthContext,
		sessionStorage: mockSessionStorage,
	}

	// Execute
	msg.Init()

	// Verify
	assert.NotNil(t, msg.Req)
	assert.NotNil(t, msg.Res)
	assert.NotNil(t, msg.Ses)
	assert.NotNil(t, msg.Vw)
	assert.NotNil(t, msg.CookieManager)
	assert.NotNil(t, msg.Context())

	// Verify auth context was used
	mockAuthContext.AssertExpectations(t)
	mockAuthStrategy.AssertExpectations(t)
	mockSession.AssertExpectations(t)
	mockSessionStorage.AssertExpectations(t)

	// Verify context values
	msgCtx := msg.Context().Value(core.MessageContextKey).(*messageContext)
	assert.NotNil(t, msgCtx)
	assert.Equal(t, req.URL, msgCtx.url)
	assert.Equal(t, req.RequestURI, msgCtx.requestURI)
	assert.NotEmpty(t, msgCtx.requestId)
	assert.Equal(t, "192.0.2.1", msgCtx.ip) // IP should be without port
}

func TestMessage_Init_WithPathParams(t *testing.T) {
	// Setup mocks
	mockDBContext := new(MockDBContext)
	mockDBConnection := new(MockDBConnection)
	mockViewEngine := new(MockEngineRenderer)
	mockAuthContext := new(MockAuthContext)
	mockSessionStorage := new(MockSessionStorage)

	// Setup DB context
	db.SetDBContext(mockDBContext)
	mockDBContext.On("GetDataSource", core.DefaultKeyInRegistrar).Return(mockDBConnection)
	mockDBConnection.On("WithContext", mock.Anything).Return(mockDBConnection)

	// Create test request with path parameters
	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/test/123", nil)

	// Setup chi router context with path params
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", "123")
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))

	// Create message instance
	msg := &Message{
		writer:         w,
		request:        req,
		viewEngine:     mockViewEngine,
		authContext:    mockAuthContext,
		sessionStorage: mockSessionStorage,
	}

	// Execute
	msg.Init()

	// Verify path parameters
	assert.Equal(t, "123", msg.Req.PathParam("id"))
}

func TestMessage_Close(t *testing.T) {
	// Setup mocks
	mockDBContext := new(MockDBContext)
	mockDBConnection := new(MockDBConnection)
	mockViewEngine := new(MockEngineRenderer)
	mockAuthContext := new(MockAuthContext)
	mockSessionStorage := new(MockSessionStorage)
	mockAuthStrategy := new(MockAuthStrategy)
	mockSession := new(MockSession)

	// Setup DB context - must be done before creating Message instance
	db.SetDBContext(mockDBContext)
	mockDBContext.On("GetDataSource", core.DefaultKeyInRegistrar).Return(mockDBConnection)
	mockDBConnection.On("WithContext", mock.Anything).Return(mockDBConnection)

	// Setup auth context and strategy
	mockAuthContext.On("ResolveAuthStrategyByContext", mock.Anything).Return(mockAuthStrategy)

	// Setup auth strategy
	mockAuthStrategy.On("CurrentSession", mock.Anything).Return(mockSession)

	// Setup session
	mockSession.On("GetItem", core.OneTimeSessionAttributeKey).Return("")

	// Create test request and response
	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/", nil)

	// Create message instance
	msg := &Message{
		writer:         w,
		request:        req,
		viewEngine:     mockViewEngine,
		authContext:    mockAuthContext,
		sessionStorage: mockSessionStorage,
	}

	// Initialize and close
	msg.Init()
	assert.NoError(t, msg.Close())
	// The response is out: a session nobody asked for is not looked up any more, which might renew
	// it with a cookie that never arrives.
	mockAuthStrategy.AssertNotCalled(t, "CurrentSession", mock.Anything)

	msg.Session().Get()
	err := msg.Close()

	// Verify
	assert.NoError(t, err)
	mockSession.AssertExpectations(t)
}

// stubRenderer writes a fixed body, which is all Render needs from an engine.
type stubRenderer struct{ body string }

func (s stubRenderer) DoRender(_ context.Context, w io.Writer, _ string, _ map[string]any) error {
	_, err := w.Write([]byte(s.body))
	return err
}
func (s stubRenderer) RegisterGlobalFunction(string, any) {}
func (s stubRenderer) RegisterGlobalVariable(string, any) {}

// TestRenderNamesItsOwnContentType. The render path wrote the template straight to the
// ResponseWriter and named nothing, so the Content-Type was whatever net/http's sniffer made
// of the first 512 bytes. That was survivable while browsers sniffed too — it is not now
// that every response carries X-Content-Type-Options: nosniff, because the browser then
// honours the guess. And the guess is wrong for a great deal of real markup:
// http.DetectContentType only recognises a fixed list of opening tags, so a fragment
// beginning <ul>, <span>, <section>, <form>, <tr> or <option> sniffs as text/plain and would
// be displayed to the visitor as source instead of being rendered.
func TestRenderNamesItsOwnContentType(t *testing.T) {
	for _, body := range []string{
		"<!DOCTYPE html><html><body>page</body></html>",
		"<ul><li>a</li></ul>",
		"<span>name</span>",
		"<section><h2>x</h2></section>",
		"<form action=/x></form>",
		"Hello, <b>world</b>",
	} {
		t.Run(body, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			scope := NewHTTPViewScope(context.Background(), recorder, stubRenderer{body: body})

			scope.Render("whatever", nil)

			assert.Equal(t, "text/html; charset=utf-8", recorder.Header().Get("Content-Type"),
				"a view renders html and has to say so rather than leave it to the sniffer")
			assert.Equal(t, body, recorder.Body.String(), "and the body is untouched")
		})
	}
}

// TestRenderLeavesAnAlreadyChosenContentTypeAlone: an app rendering a template that is not
// html — a sitemap, an RSS feed, a plain-text mail body — sets the type before rendering, and
// that choice has to win.
func TestRenderLeavesAnAlreadyChosenContentTypeAlone(t *testing.T) {
	recorder := httptest.NewRecorder()
	recorder.Header().Set("Content-Type", "application/xml; charset=utf-8")
	scope := NewHTTPViewScope(context.Background(), recorder, stubRenderer{body: "<urlset/>"})

	scope.Render("sitemap", nil)

	assert.Equal(t, "application/xml; charset=utf-8", recorder.Header().Get("Content-Type"))
}
