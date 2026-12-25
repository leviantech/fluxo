// Copyright 2025 M Reyhan Fahlevi
// Licensed under the MIT License. See LICENSE for details.

package fluxoagent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"log"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/leviantech/fluxo"
	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/session"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

// post sends body as JSON to path, with headers given as name, value pairs.
func post(app http.Handler, path, body string, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	app.ServeHTTP(w, r)
	return w
}

type sseEvent struct{ Name, Data string }

// sse splits an event-stream body into its events.
func sse(body string) []sseEvent {
	var out []sseEvent
	for _, block := range strings.Split(body, "\n\n") {
		if strings.TrimSpace(block) == "" {
			continue
		}
		var e sseEvent
		var data []string
		for _, line := range strings.Split(block, "\n") {
			switch {
			case strings.HasPrefix(line, "event: "):
				e.Name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				data = append(data, strings.TrimPrefix(line, "data: "))
			}
		}
		e.Data = strings.Join(data, "\n")
		out = append(out, e)
	}
	return out
}

type sessionData struct {
	SessionID string `json:"session_id"`
	New       bool   `json:"new"`
}

// sessionOf decodes the session event that starts body.
func sessionOf(t *testing.T, body string) sessionData {
	t.Helper()
	ev := sse(body)
	if len(ev) == 0 || ev[0].Name != "session" {
		t.Fatalf("no session event first: %+v", ev)
	}
	var s sessionData
	if err := json.Unmarshal([]byte(ev[0].Data), &s); err != nil {
		t.Fatal(err)
	}
	return s
}

// errorRecorder is a WithErrorHandler function that keeps what it receives.
type errorRecorder struct {
	mu   sync.Mutex
	errs []error
	got  chan error
}

func newErrorRecorder() *errorRecorder { return &errorRecorder{got: make(chan error, 16)} }

func (r *errorRecorder) handle(_ *fluxo.Context, err error) {
	r.mu.Lock()
	r.errs = append(r.errs, err)
	r.mu.Unlock()
	r.got <- err
}

func (r *errorRecorder) all() []error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]error(nil), r.errs...)
}

const genericErrorData = `{"message":"the agent could not complete the request"}`

func TestChat_StreamsEvents(t *testing.T) {
	app := fluxo.New()
	app.POST("/chat", Chat(newAgent(t, newFakeModel(say(text("Hello"))))))
	w := post(app, "/chat", `{"message":"hi"}`)
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("%d %s", w.Code, w.Header().Get("Content-Type"))
	}
	ev := sse(w.Body.String())
	if len(ev) != 3 || ev[0].Name != "session" || ev[1].Name != "delta" || ev[2].Name != "done" {
		t.Fatalf("%+v", ev)
	}
	var s struct {
		SessionID string `json:"session_id"`
		New       bool   `json:"new"`
	}
	if err := json.Unmarshal([]byte(ev[0].Data), &s); err != nil {
		t.Fatal(err)
	}
	if len(s.SessionID) != 32 || !s.New || ev[1].Data != `{"text":"Hello"}` {
		t.Fatalf("%+v %s", s, ev[1].Data)
	}
}

func TestChat_MissingMessageIsAPlain400(t *testing.T) {
	app := fluxo.New()
	app.POST("/chat", Chat(newAgent(t, newFakeModel())))
	w := post(app, "/chat", `{}`)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "Validation failed") {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
}

func TestChat_SessionsContinueAndUnknownIdsAreReplaced(t *testing.T) {
	m := newFakeModel(say(text("one")), say(text("two")), say(text("three")))
	app := fluxo.New()
	app.POST("/chat", Chat(newAgent(t, m)))
	chat := func(body string) sessionData { return sessionOf(t, post(app, "/chat", body).Body.String()) }

	first := chat(`{"message":"first"}`)
	if !first.New || len(first.SessionID) != 32 {
		t.Fatalf("first: %+v", first)
	}

	second := chat(`{"message":"second","session_id":"` + first.SessionID + `"}`)
	if second.New || second.SessionID != first.SessionID {
		t.Fatalf("second: %+v, want %s continued", second, first.SessionID)
	}
	if got := userTexts(m.requests()[1]); !slices.Equal(got, []string{"first", "second"}) {
		t.Fatalf("second request saw %v", got)
	}

	third := chat(`{"message":"third","session_id":"made-up"}`)
	if !third.New || len(third.SessionID) != 32 || third.SessionID == first.SessionID || third.SessionID == "made-up" {
		t.Fatalf("third: %+v", third)
	}
	if got := userTexts(m.requests()[2]); !slices.Equal(got, []string{"third"}) {
		t.Fatalf("third request saw %v", got)
	}
}

func TestChat_UserID(t *testing.T) {
	svc := session.InMemoryService()
	m := newFakeModel(say(text("a")), say(text("b")))
	a, err := New(Config{Name: "weather", Model: m, Sessions: svc})
	if err != nil {
		t.Fatal(err)
	}
	app := fluxo.New()
	app.POST("/anon", Chat(a))
	app.POST("/user", Chat(a, WithUserID(func(c *fluxo.Context) string { return c.GetHeader("X-User") })))
	post(app, "/anon", `{"message":"hi"}`)
	post(app, "/user", `{"message":"hi"}`, "X-User", "u7")
	for _, uid := range []string{AnonymousUserID, "u7"} {
		res, err := svc.List(context.Background(), &session.ListRequest{AppName: "weather", UserID: uid})
		if err != nil || len(res.Sessions) != 1 {
			t.Fatalf("user %q: %v %v", uid, res, err)
		}
	}
}

func TestChat_EmptyUserIDIsAnError(t *testing.T) {
	m := newFakeModel(say(text("x")))
	errs := newErrorRecorder()
	app := fluxo.New()
	app.POST("/chat", Chat(newAgent(t, m),
		WithUserID(func(*fluxo.Context) string { return "" }),
		WithErrorHandler(errs.handle)))
	ev := sse(post(app, "/chat", `{"message":"hi"}`).Body.String())
	if len(ev) != 1 || ev[0].Name != "error" || len(m.requests()) != 0 {
		t.Fatalf("%+v, model calls %d", ev, len(m.requests()))
	}
	if ev[0].Data != genericErrorData {
		t.Fatalf("client saw %s", ev[0].Data)
	}
	if got := errs.all(); len(got) != 1 || !strings.Contains(got[0].Error(), "empty user id") {
		t.Fatalf("error handler got %v", got)
	}
}

func TestChat_WithModelContextFunc(t *testing.T) {
	m := newFakeModel(say(text("ok")))
	a, _ := New(Config{Name: "support", Model: m, Instruction: "You are helping {user_name}."})
	app := fluxo.New()
	app.POST("/chat", Chat(a, WithModelContextFunc(func(c *fluxo.Context) map[string]any {
		return map[string]any{"user_name": c.GetHeader("X-Name")}
	})))
	post(app, "/chat", `{"message":"hi"}`, "X-Name", "Rey")
	if got := systemInstruction(m.requests()[0]); !strings.Contains(got, "helping Rey") {
		t.Fatalf("%q", got)
	}
}

func TestChat_RequestContextReachesTheTool(t *testing.T) {
	var seen any
	whoami := fluxo.Define("whoami", "Report the tenant",
		func(ctx context.Context, _ struct{}) (map[string]any, error) {
			seen = ctx.Value(ctxKey{})
			return map[string]any{"ok": true}, nil
		})
	a := newAgent(t, newFakeModel(say(call("whoami", nil)), say(text("done"))), ToolOf(whoami))
	app := fluxo.New()
	app.Use(func(c *gin.Context) {
		(&fluxo.Context{Context: c}).SetContextValue(ctxKey{}, "tenant-1")
		c.Next()
	})
	app.POST("/chat", Chat(a))
	ev := sse(post(app, "/chat", `{"message":"who am I?"}`).Body.String())
	var names []string
	for _, e := range ev {
		names = append(names, e.Name)
	}
	if !slices.Equal(names, []string{"session", "tool_call", "tool_result", "delta", "done"}) {
		t.Fatalf("%+v", ev)
	}
	if seen != "tenant-1" {
		t.Fatalf("tool saw %v", seen)
	}
}

func TestChat_RunErrorIsExactlyOneErrorEvent(t *testing.T) {
	errs := newErrorRecorder()
	app := fluxo.New()
	app.POST("/chat", Chat(newAgent(t, newFakeModel(failWith(errors.New("quota exceeded")))),
		WithErrorHandler(errs.handle)))
	ev := sse(post(app, "/chat", `{"message":"hi"}`).Body.String())
	if len(ev) != 2 || ev[0].Name != "session" || ev[1].Name != "error" ||
		ev[1].Data != genericErrorData || strings.Contains(ev[1].Data, "quota exceeded") {
		t.Fatalf("%+v", ev)
	}
	if got := errs.all(); len(got) != 1 || !strings.Contains(got[0].Error(), "quota exceeded") {
		t.Fatalf("error handler got %v", got)
	}
}

// Without WithErrorHandler, a run error is written with the standard logger,
// and a cancelled run (a client that went away) is not.
func TestChat_DefaultErrorHandlerLogsRunErrorsButNotCancellation(t *testing.T) {
	var buf bytes.Buffer
	prevOut, prevFlags := log.Writer(), log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	t.Cleanup(func() { log.SetOutput(prevOut); log.SetFlags(prevFlags) })

	app := fluxo.New()
	app.POST("/fail", Chat(newAgent(t, newFakeModel(failWith(errors.New("quota exceeded"))))))
	app.POST("/cancel", Chat(newAgent(t, newFakeModel(blockUntilCancelled()))))

	post(app, "/fail", `{"message":"hi"}`)
	if got := buf.String(); got != "fluxoagent: chat: quota exceeded\n" {
		t.Fatalf("logged %q", got)
	}

	buf.Reset()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := httptest.NewRequest(http.MethodPost, "/cancel", strings.NewReader(`{"message":"hi"}`)).WithContext(ctx)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	app.ServeHTTP(w, r)
	if ev := sse(w.Body.String()); len(ev) == 0 || ev[len(ev)-1].Name != "error" {
		t.Fatalf("cancelled run did not end in an error event: %+v", ev)
	}
	if buf.Len() != 0 {
		t.Fatalf("cancelled run was logged: %q", buf.String())
	}

	// A provider whose cancelled call fails with an error of its own: the
	// client has gone, so it is not logged either.
	buf.Reset()
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	gone := fluxo.New()
	gone.POST("/chat", Chat(newAgent(t, &goneClientModel{cancel: cancel})))
	r = httptest.NewRequest(http.MethodPost, "/chat", strings.NewReader(`{"message":"hi"}`)).WithContext(ctx)
	r.Header.Set("Content-Type", "application/json")
	gone.ServeHTTP(httptest.NewRecorder(), r)
	if buf.Len() != 0 {
		t.Fatalf("run of a client that went away was logged: %q", buf.String())
	}
}

// goneClientModel stands for a model provider whose call, when the client
// goes away, fails with an error that is not context.Canceled: it cancels the
// request (the client leaves), then reports a connection error.
type goneClientModel struct{ cancel context.CancelFunc }

func (m *goneClientModel) Name() string { return "gone" }

func (m *goneClientModel) GenerateContent(ctx context.Context, _ *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		m.cancel()
		<-ctx.Done()
		yield(nil, errors.New("upstream connection reset"))
	}
}

// The error a goneClientModel run reports is not context.Canceled, so the
// default handler must look at the request's context, not only the error.
func TestChat_GoneClientErrorIsNotACancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errs := newErrorRecorder()
	app := fluxo.New()
	app.POST("/chat", Chat(newAgent(t, &goneClientModel{cancel: cancel}), WithErrorHandler(errs.handle)))
	r := httptest.NewRequest(http.MethodPost, "/chat", strings.NewReader(`{"message":"hi"}`)).WithContext(ctx)
	r.Header.Set("Content-Type", "application/json")
	app.ServeHTTP(httptest.NewRecorder(), r)
	got := errs.all()
	if len(got) != 1 || errors.Is(got[0], context.Canceled) || !strings.Contains(got[0].Error(), "upstream connection reset") {
		t.Fatalf("error handler got %v", got)
	}
}

// limitWriter is a response writer that accepts the first ok body writes and
// fails the rest, like a connection that drops mid-stream. It keeps what it
// accepted.
type limitWriter struct {
	header http.Header
	ok     int
	body   bytes.Buffer
}

func (w *limitWriter) Header() http.Header { return w.header }
func (w *limitWriter) WriteHeader(int)     {}
func (w *limitWriter) Flush()              {}
func (w *limitWriter) Write(p []byte) (int, error) {
	if w.ok == 0 {
		return 0, errors.New("broken pipe")
	}
	w.ok--
	return w.body.Write(p)
}

// The error handler is called at most once per request, whichever of the run
// and the connection fails first.
func TestChat_ErrorHandlerIsCalledOncePerRequest(t *testing.T) {
	serve := func(m model.LLM, ok int) (*limitWriter, []error) {
		errs := newErrorRecorder()
		app := fluxo.New()
		app.POST("/chat", Chat(newAgent(t, m), WithErrorHandler(errs.handle)))
		r := httptest.NewRequest(http.MethodPost, "/chat", strings.NewReader(`{"message":"hi"}`))
		r.Header.Set("Content-Type", "application/json")
		w := &limitWriter{header: http.Header{}, ok: ok}
		app.ServeHTTP(w, r)
		return w, errs.all()
	}

	t.Run("the first send fails", func(t *testing.T) {
		w, got := serve(newFakeModel(say(text("x"))), 0)
		if len(got) != 1 || !strings.Contains(got[0].Error(), "send") || !strings.Contains(got[0].Error(), "broken pipe") {
			t.Fatalf("error handler got %v", got)
		}
		if w.body.Len() != 0 {
			t.Fatalf("sent %q", w.body.String())
		}
	})

	t.Run("the run fails, then sending its error event fails", func(t *testing.T) {
		w, got := serve(newFakeModel(failWith(errors.New("quota exceeded"))), 1)
		if len(got) != 1 || !strings.Contains(got[0].Error(), "quota exceeded") {
			t.Fatalf("error handler got %v", got)
		}
		if ev := sse(w.body.String()); len(ev) != 1 || ev[0].Name != "session" {
			t.Fatalf("sent %+v", ev)
		}
	})
}

// nanTool is an ADK function tool whose result JSON cannot encode.
func nanTool(t *testing.T) tool.Tool {
	t.Helper()
	nt, err := functiontool.New(functiontool.Config{Name: "measure", Description: "Measure something"},
		func(agent.Context, struct{}) (map[string]any, error) {
			return map[string]any{"value": math.NaN()}, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	return nt
}

// An event that cannot be sent ends the stream with the one client-safe error
// event, and the error handler gets the encode failure.
func TestChat_UnsendableEventEndsWithOneGenericErrorEvent(t *testing.T) {
	a, err := New(Config{Name: "weather", Model: newFakeModel(say(call("measure", nil)), say(text("unused"))), ADKTools: []tool.Tool{nanTool(t)}})
	if err != nil {
		t.Fatal(err)
	}
	errs := newErrorRecorder()
	app := fluxo.New()
	app.POST("/chat", Chat(a, WithErrorHandler(errs.handle)))
	srv := httptest.NewServer(app)
	defer srv.Close()

	res, err := http.Post(srv.URL+"/chat", "application/json", strings.NewReader(`{"message":"measure"}`))
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	srv.Close() // waits for the handler to return

	ev := sse(string(body))
	errorEvents := 0
	for _, e := range ev {
		if e.Name == "error" {
			errorEvents++
		}
		if strings.Contains(e.Data, "Stream error") || strings.Contains(e.Data, "NaN") {
			t.Fatalf("event leaks internal text: %+v", e)
		}
	}
	if len(ev) == 0 || errorEvents != 1 || ev[len(ev)-1].Name != "error" || ev[len(ev)-1].Data != genericErrorData {
		t.Fatalf("%+v", ev)
	}
	if got := errs.all(); len(got) != 1 || !strings.Contains(got[0].Error(), "encode") {
		t.Fatalf("error handler got %v", got)
	}
}

// Concurrent requests to one app, the first ever made to a freshly built
// agent, each get their own session and reply.
func TestChat_ConcurrentRequests(t *testing.T) {
	const n = 8
	turns := make([]turn, n)
	for i := range turns {
		turns[i] = say(text("reply"))
	}
	app := fluxo.New()
	app.POST("/chat", Chat(newAgent(t, newFakeModel(turns...))))

	bodies := make([]string, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			bodies[i] = post(app, "/chat", `{"message":"hi"}`).Body.String()
		}()
	}
	close(start)
	wg.Wait()

	ids := map[string]bool{}
	for i, body := range bodies {
		ev := sse(body)
		if len(ev) != 3 || ev[0].Name != "session" || ev[1].Data != `{"text":"reply"}` || ev[2].Name != "done" {
			t.Fatalf("request %d: %+v", i, ev)
		}
		var s sessionData
		if err := json.Unmarshal([]byte(ev[0].Data), &s); err != nil || !s.New || len(s.SessionID) != 32 {
			t.Fatalf("request %d: session %+v %v", i, s, err)
		}
		ids[s.SessionID] = true
	}
	if len(ids) != n {
		t.Fatalf("%d distinct sessions for %d requests", len(ids), n)
	}
}

func TestChat_ClientDisconnectCancelsTheRun(t *testing.T) {
	m := newFakeModel(blockUntilCancelled())
	errs := newErrorRecorder()
	app := fluxo.New()
	app.POST("/chat", Chat(newAgent(t, m), WithErrorHandler(errs.handle)))
	srv := httptest.NewServer(app)
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", srv.URL+"/chat", strings.NewReader(`{"message":"hi"}`))
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if line, err := bufio.NewReader(res.Body).ReadString('\n'); err != nil || line != "event: session\n" {
		t.Fatalf("first line %q, %v", line, err) // the session event has started arriving
	}
	// Disconnect only once the model is running: a run cancelled before it
	// reaches the model ends without calling it, and cancelled() would never
	// close.
	for deadline := time.Now().Add(5 * time.Second); len(m.requests()) == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the model was not called")
		}
	}
	cancel()
	select {
	case <-m.cancelled():
	case <-time.After(5 * time.Second):
		t.Fatal("run was not cancelled after the client went away")
	}
	select {
	case err := <-errs.got:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error handler got %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("error handler was not called for the cancelled run")
	}
	srv.Close() // waits for the handler to return
	if got := errs.all(); len(got) != 1 {
		t.Fatalf("error handler called %d times: %v", len(got), got)
	}
}

func TestChat_AppearsInOpenAPI(t *testing.T) {
	a := newAgent(t, newFakeModel())
	app := fluxo.New().WithSwagger("t", "1")
	app.POST("/chat", Chat(a))

	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/openapi.json", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var spec struct {
		Paths map[string]map[string]struct {
			RequestBody struct {
				Content map[string]struct {
					Schema struct {
						Ref string `json:"$ref"`
					} `json:"schema"`
				} `json:"content"`
			} `json:"requestBody"`
			Responses map[string]struct {
				Content map[string]any `json:"content"`
			} `json:"responses"`
		} `json:"paths"`
		Components struct {
			Schemas map[string]struct {
				Properties map[string]any `json:"properties"`
				Required   []string       `json:"required"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &spec); err != nil {
		t.Fatalf("spec is not JSON: %v", err)
	}
	op, ok := spec.Paths["/chat"]["post"]
	if !ok {
		t.Fatalf("no POST /chat in %s", w.Body.String())
	}
	body, ok := op.RequestBody.Content["application/json"]
	schema := spec.Components.Schemas[strings.TrimPrefix(body.Schema.Ref, "#/components/schemas/")]
	if !ok || schema.Properties["message"] == nil || schema.Properties["session_id"] == nil ||
		!slices.Contains(schema.Required, "message") {
		t.Fatalf("request body %+v", op.RequestBody)
	}
	if _, ok := op.Responses["200"].Content["text/event-stream"]; !ok {
		t.Fatalf("200 response %+v", op.Responses["200"])
	}
}

func TestForward_FromAHandlerThatCallsAUsecase(t *testing.T) {
	a := newAgent(t, newFakeModel(say(text("Hello"))))
	usecase := func(ctx context.Context, userID, msg string) iter.Seq[Event] {
		return a.Stream(ctx, userID, "", msg)
	}
	type req struct {
		Text string `json:"text" validate:"required"`
	}
	app := fluxo.New()
	app.POST("/support", fluxo.HandleSSE(func(c *fluxo.Context, r req, s *fluxo.SSEStream) error {
		return Forward(s, usecase(c.Request.Context(), "u1", r.Text))
	}))
	ev := sse(post(app, "/support", `{"text":"hi"}`).Body.String())
	if len(ev) != 3 || ev[2].Name != "done" {
		t.Fatalf("%+v", ev)
	}
}

// failingWriter is a response writer whose body writes fail, like a
// connection the client has closed.
type failingWriter struct{ header http.Header }

func (w *failingWriter) Header() http.Header             { return w.header }
func (w *failingWriter) Write([]byte) (int, error)       { return 0, errors.New("broken pipe") }
func (w *failingWriter) WriteHeader(int)                 {}
func (w *failingWriter) Flush()                          {}
func (w *failingWriter) WriteString(string) (int, error) { return 0, errors.New("broken pipe") }

// newStream opens an SSE stream on a fresh gin context writing to w.
func newStream(t *testing.T, w http.ResponseWriter) *fluxo.SSEStream {
	t.Helper()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
	s := fluxo.NewSSEStream(&fluxo.Context{Context: c})
	t.Cleanup(s.Close)
	return s
}

// events yields evs in order and counts how many the consumer took.
func events(read *int, evs ...Event) iter.Seq[Event] {
	return func(yield func(Event) bool) {
		for _, e := range evs {
			*read++
			if !yield(e) {
				return
			}
		}
	}
}

func TestForward_StopsAtAWriteErrorAndAfterTheLastEvent(t *testing.T) {
	read := 0
	err := Forward(newStream(t, &failingWriter{header: http.Header{}}),
		events(&read, Event{Kind: KindSession, SessionID: "s"}, Event{Kind: KindDelta, Text: "x"}, Event{Kind: KindDone}))
	if err == nil || !strings.Contains(err.Error(), "broken pipe") || read != 1 {
		t.Fatalf("write error: err %v, read %d events", err, read)
	}

	for _, last := range []Event{{Kind: KindDone}, {Kind: KindError, Err: errors.New("internal")}} {
		read = 0
		w := httptest.NewRecorder()
		err := Forward(newStream(t, w), events(&read, Event{Kind: KindDelta, Text: "x"}, last, Event{Kind: KindDelta, Text: "after"}))
		ev := sse(w.Body.String())
		if err != nil || read != 2 || len(ev) != 2 || ev[1].Name != string(last.Kind) {
			t.Fatalf("after %s: err %v, read %d, sent %+v", last.Kind, err, read, ev)
		}
		if last.Kind == KindError && ev[1].Data != genericErrorData {
			t.Fatalf("error event data %s", ev[1].Data)
		}
	}
}

// Protects: events that end without a done or error event are all sent, and
// Forward then returns nil.
func TestForward_EventsWithoutALastEvent(t *testing.T) {
	read := 0
	w := httptest.NewRecorder()
	err := Forward(newStream(t, w), events(&read, Event{Kind: KindSession, SessionID: "s"}, Event{Kind: KindDelta, Text: "x"}))
	if got := names(w.Body.String()); err != nil || read != 2 || !slices.Equal(got, []string{"session", "delta"}) {
		t.Fatalf("err %v, read %d, sent %v", err, read, got)
	}
}

// names returns the event names of an event-stream body, in order.
func names(body string) []string {
	var out []string
	for _, e := range sse(body) {
		out = append(out, e.Name)
	}
	return out
}

// Protects: a filter can drop tool events from the stream, and it is never
// shown the session, done or error events, which are always sent.
func TestChat_EventFilterDropsToolEvents(t *testing.T) {
	var calls int
	var filtered []EventKind
	var mu sync.Mutex
	a := newAgent(t, newFakeModel(say(call("get_weather", map[string]any{"city": "Jakarta"})), say(text("30C")),
		failWith(errors.New("quota exceeded"))), ToolOf(weatherFunc(&calls)))
	app := fluxo.New()
	app.POST("/chat", Chat(a, WithErrorHandler(func(*fluxo.Context, error) {}),
		WithEventFilter(func(e Event) (Event, bool) {
			mu.Lock()
			filtered = append(filtered, e.Kind)
			mu.Unlock()
			return e, e.Kind != KindToolCall && e.Kind != KindToolResult
		})))

	w := post(app, "/chat", `{"message":"weather?"}`)
	if got := names(w.Body.String()); !slices.Equal(got, []string{"session", "delta", "done"}) || calls != 1 {
		t.Fatalf("sent %v, tool ran %d times", got, calls)
	}
	w = post(app, "/chat", `{"message":"again"}`)
	if got := names(w.Body.String()); !slices.Equal(got, []string{"session", "error"}) {
		t.Fatalf("sent %v", got)
	}
	if want := []EventKind{KindToolCall, KindToolResult, KindDelta}; !slices.Equal(filtered, want) {
		t.Fatalf("filter saw %v, want %v", filtered, want)
	}
}

// Protects: the event a filter returns is sent in place of the original, and
// a filter that returns a session, done or error event cannot break the
// stream's contract: that event is dropped.
func TestChat_EventFilterRedactsAToolResult(t *testing.T) {
	var calls int
	a := newAgent(t, newFakeModel(say(call("get_weather", map[string]any{"city": "Jakarta"})), say(text("30C"))),
		ToolOf(weatherFunc(&calls)))
	app := fluxo.New()
	app.POST("/chat", Chat(a, WithEventFilter(func(e Event) (Event, bool) {
		switch e.Kind {
		case KindToolResult:
			e.Result = map[string]any{"redacted": true}
		case KindDelta:
			return Event{Kind: KindDone}, true // not allowed: dropped
		}
		return e, true
	})))
	ev := sse(post(app, "/chat", `{"message":"weather?"}`).Body.String())
	var got []string
	for _, e := range ev {
		got = append(got, e.Name)
	}
	if !slices.Equal(got, []string{"session", "tool_call", "tool_result", "done"}) {
		t.Fatalf("sent %+v", ev)
	}
	if ev[2].Data != `{"name":"get_weather","result":{"redacted":true}}` {
		t.Fatalf("tool_result %s", ev[2].Data)
	}
}

// Protects: WithEventFilter(nil) leaves events unfiltered.
func TestChat_NilEventFilterIsIgnored(t *testing.T) {
	app := fluxo.New()
	app.POST("/chat", Chat(newAgent(t, newFakeModel(say(text("Hello")))), WithEventFilter(nil)))
	if got := names(post(app, "/chat", `{"message":"hi"}`).Body.String()); !slices.Equal(got, []string{"session", "delta", "done"}) {
		t.Fatalf("sent %v", got)
	}
}

// Protects: the default error handler does not log a client fault, a
// fluxo.HTTPError below 500 (value or pointer, direct or wrapped), and still
// logs everything else.
func TestChat_DefaultErrorHandlerSkipsClientFaults(t *testing.T) {
	logs := captureLog(t)
	app := fluxo.New()
	app.POST("/chat", Chat(newAgent(t, newFakeModel())))
	if got := names(post(app, "/chat", `{"message":"   "}`).Body.String()); !slices.Equal(got, []string{"error"}) {
		t.Fatalf("sent %v", got)
	}
	var typedNil *fluxo.HTTPError
	for _, err := range []error{
		fluxo.BadRequest("message is required"),
		&fluxo.HTTPError{Status: 404, Message: "no such session"},
		fmt.Errorf("lookup: %w", fluxo.Forbidden("not yours")),
	} {
		logChatError(nil, err)
	}
	if got := logs.String(); got != "" {
		t.Fatalf("client faults were logged: %q", got)
	}
	for _, err := range []error{
		fluxo.InternalServerError("database is down"),
		fmt.Errorf("wrapped: %w", typedNil),
		errors.New("quota exceeded"),
	} {
		logChatError(nil, err)
	}
	if got := strings.Count(logs.String(), "fluxoagent: chat: "); got != 3 {
		t.Fatalf("logged %d server errors, want 3: %q", got, logs.String())
	}
}
