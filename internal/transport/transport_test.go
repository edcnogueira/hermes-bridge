package transport_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/edcnogueira/hermes-bridge/internal/bridge"
	"github.com/edcnogueira/hermes-bridge/internal/transport/mcptransport"
	"github.com/edcnogueira/hermes-bridge/internal/transport/pluginapi"
)

const pluginToken = "plugin-token-0123456789abcdef0123456789"

var _ = Describe("hermes-bridge", func() {
	var (
		ctx      context.Context
		dataDir  string
		filesDir string
		b        *bridge.Bridge
		plugin   *httptest.Server
		session  *mcp.ClientSession

		sentMu sync.Mutex
		sent   [][]string
	)

	start := func(commandTimeout time.Duration) {
		var err error
		b, err = bridge.New(bridge.Options{
			DataDir:        dataDir,
			FilesDir:       filesDir,
			HermesBin:      "hermes",
			NotifyTarget:   "telegram",
			CommandTimeout: commandTimeout,
			Run: func(_ context.Context, name string, args ...string) error {
				sentMu.Lock()
				defer sentMu.Unlock()
				sent = append(sent, append([]string{name}, args...))
				return nil
			},
		})
		Expect(err).NotTo(HaveOccurred())

		plugin = httptest.NewServer(pluginapi.Handler(b, pluginToken))
		DeferCleanup(plugin.Close)

		server := mcptransport.New(b, mcptransport.Options{Version: "test"}).Server()
		serverT, clientT := mcp.NewInMemoryTransports()
		serverSession, err := server.Connect(ctx, serverT, nil)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = serverSession.Close() })
		session, err = mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, clientT, nil)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = session.Close() })
	}

	BeforeEach(func() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 30*time.Second)
		DeferCleanup(cancel)
		dataDir = GinkgoT().TempDir()
		filesDir = filepath.Join(dataDir, "files")
		sent = nil
		start(5 * time.Second)
	})

	mac := func(method, path, token, body string) (int, string) {
		req, err := http.NewRequestWithContext(ctx, method, plugin.URL+path, strings.NewReader(body))
		Expect(err).NotTo(HaveOccurred())
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		Expect(err).NotTo(HaveOccurred())
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(resp.Body)
		Expect(err).NotTo(HaveOccurred())
		return resp.StatusCode, string(raw)
	}
	pollNow := func() int {
		code, _ := mac("GET", "/v1/poll?wait=0", pluginToken, "")
		return code
	}

	macAnswers := func(answer string) <-chan bridge.Command {
		got := make(chan bridge.Command, 1)
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer GinkgoRecover()
			code, body := mac("GET", "/v1/poll?wait=10", pluginToken, "")
			Expect(code).To(Equal(http.StatusOK), body)
			var cmd bridge.Command
			Expect(json.Unmarshal([]byte(body), &cmd)).To(Succeed())
			code, _ = mac("POST", "/v1/commands/"+cmd.ID+"/result", pluginToken, answer)
			Expect(code).To(Equal(http.StatusNoContent))
			got <- cmd
		}()
		DeferCleanup(func() { <-done })
		Eventually(func() bool { online, _ := b.Mac(); return online }).Should(BeTrue())
		return got
	}
	call := func(name string, args map[string]any) *mcp.CallToolResult {
		res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		Expect(err).NotTo(HaveOccurred())
		return res
	}
	text := func(res *mcp.CallToolResult) string {
		var sb strings.Builder
		for _, c := range res.Content {
			if t, ok := c.(*mcp.TextContent); ok {
				sb.WriteString(t.Text)
			}
		}
		return sb.String()
	}
	structured := func(res *mcp.CallToolResult) map[string]any {
		Expect(res.IsError).To(BeFalse(), text(res))
		m, ok := res.StructuredContent.(map[string]any)
		Expect(ok).To(BeTrue())
		return m
	}
	errorText := func(res *mcp.CallToolResult) string {
		Expect(res.IsError).To(BeTrue())
		return text(res)
	}
	startJob := func() string {
		macAnswers(`{"ok":true,"result":{"pane":"%7","cwd":"/Users/u/site"}}`)
		out := structured(call("job_start", map[string]any{"project": "site", "prompt": "write the report", "approval": "v1.signed"}))
		Expect(out).To(HaveKeyWithValue("pane", "%7"))
		id, _ := out["job_id"].(string)
		Expect(id).To(HaveLen(32))
		return id
	}
	sentMessages := func() [][]string {
		sentMu.Lock()
		defer sentMu.Unlock()
		return sent
	}

	It("refuses a forwarded call while the Mac is offline and queues nothing", func() {
		res := call("sessions_list", map[string]any{"approval": "v1.signed"})
		Expect(errorText(res)).To(Equal("Mac offline (last seen never): nothing was sent"))
		Expect(pollNow()).To(Equal(http.StatusNoContent))
	})

	It("hands a forwarded call to the waiting poll and returns the posted result", func() {
		By("answering ok")
		got := macAnswers(`{"ok":true,"result":{"sessions":[{"pane":"%1","title":"api"}]}}`)
		res := call("sessions_list", map[string]any{"approval": "v1.signed"})
		Expect(structured(res)).To(Equal(map[string]any{"sessions": []any{map[string]any{"pane": "%1", "title": "api"}}}))
		Expect(text(res)).To(MatchJSON(`{"sessions":[{"pane":"%1","title":"api"}]}`))
		cmd := <-got
		Expect(cmd.Token).To(Equal("v1.signed"))

		By("answering the same command again")
		code, _ := mac("POST", "/v1/commands/"+cmd.ID+"/result", pluginToken, `{"ok":true,"result":1}`)
		Expect(code).To(Equal(http.StatusNotFound))

		By("answering ok:false")
		macAnswers(`{"ok":false,"error":"no pane named api"}`)
		res = call("pane_read", map[string]any{"pane": "api", "approval": "v1.signed"})
		Expect(errorText(res)).To(Equal("no pane named api"))
	})

	It("refuses a forwarded call with an empty approval", func() {
		Expect(pollNow()).To(Equal(http.StatusNoContent))
		res := call("pane_send", map[string]any{"pane": "api", "text": "ls"})
		Expect(errorText(res)).To(Equal("missing approval token: is the hermes-bridge-approval Hermes plugin enabled?"))
		Expect(pollNow()).To(Equal(http.StatusNoContent))
	})

	It("drops a command that times out before any poll takes it", func() {
		start(100 * time.Millisecond)
		Expect(pollNow()).To(Equal(http.StatusNoContent))
		res := call("sessions_list", map[string]any{"approval": "v1.signed"})
		Expect(errorText(res)).To(ContainSubstring("never picked the command up"))
		Expect(pollNow()).To(Equal(http.StatusNoContent))
	})

	It("refuses plugin routes without the right bearer", func() {
		routes := [][2]string{
			{"GET", "/v1/poll?wait=0"},
			{"POST", "/v1/commands/abc/result"},
			{"PUT", "/v1/jobs/abc/files/a.txt"},
			{"POST", "/v1/jobs/abc/done"},
		}
		for _, route := range routes {
			for _, token := range []string{"", "wrong-" + pluginToken} {
				code, _ := mac(route[0], route[1], token, `{}`)
				Expect(code).To(Equal(http.StatusUnauthorized), "%s %s with token %q", route[0], route[1], token)
			}
		}
		code, body := mac("GET", "/healthz", "", "")
		Expect(code).To(Equal(http.StatusOK))
		Expect(body).To(Equal("ok"))
	})

	It("stores uploads under the job's directory and rejects other names and jobs", func() {
		id := startJob()
		put := func(job, name, content string) int {
			code, _ := mac("PUT", "/v1/jobs/"+job+"/files/"+url.PathEscape(name), pluginToken, content)
			return code
		}
		for _, name := range []string{"../x", ".env", "a/b", `a\b`} {
			Expect(put(id, name, "x")).To(Equal(http.StatusBadRequest), name)
		}
		Expect(put("0123456789abcdef0123456789abcdef", "report.pdf", "x")).To(Equal(http.StatusNotFound))

		Expect(put(id, "report.pdf", "first")).To(Equal(http.StatusNoContent))
		Expect(put(id, "report.pdf", "second")).To(Equal(http.StatusNoContent))
		stored, err := os.ReadFile(filepath.Join(filesDir, id, "report.pdf")) //nolint:gosec
		Expect(err).NotTo(HaveOccurred())
		Expect(string(stored)).To(Equal("second"))
		entries, err := os.ReadDir(filepath.Join(filesDir, id))
		Expect(err).NotTo(HaveOccurred())
		Expect(entries).To(HaveLen(1))
		Expect(filepath.Join(dataDir, "x")).NotTo(BeAnExistingFile())
	})

	It("tracks a job from job_start to done and notifies once", func() {
		By("starting the job")
		id := startJob()
		job := structured(call("job_get", map[string]any{"id": id}))
		Expect(job).To(And(
			HaveKeyWithValue("state", "running"),
			HaveKeyWithValue("project", "site"),
			HaveKeyWithValue("prompt", "write the report"),
			HaveKeyWithValue("pane", "%7"),
			HaveKeyWithValue("cwd", "/Users/u/site"),
			HaveKeyWithValue("exit_status", BeNil()),
		))
		status := structured(call("status", nil))
		Expect(status).To(HaveKeyWithValue("mac_online", true))
		Expect(status["jobs"]).To(ConsistOf(And(HaveKeyWithValue("id", id), HaveKeyWithValue("state", "running"))))

		By("finishing it")
		done := `{"status":0,"result":"Report written.","files":["report.pdf"]}`
		code, _ := mac("POST", "/v1/jobs/"+id+"/done", pluginToken, done)
		Expect(code).To(Equal(http.StatusNoContent))
		reportPath := filepath.Join(filesDir, id, "report.pdf")
		Expect(filepath.IsAbs(reportPath)).To(BeTrue())
		job = structured(call("job_get", map[string]any{"id": id}))
		Expect(job).To(And(
			HaveKeyWithValue("state", "done"),
			HaveKeyWithValue("exit_status", Equal(json.Number("0"))),
			HaveKeyWithValue("result", "Report written."),
			HaveKeyWithValue("files", []any{reportPath}),
		))
		Expect(sentMessages()).To(Equal([][]string{
			{"hermes", "send", "--to", "telegram", "✅ Tarefa concluída · site\njob " + id + "\n\nReport written."},
			{"hermes", "send", "--to", "telegram", "[[as_document]] MEDIA:" + reportPath},
		}))

		By("reporting done a second time")
		code, _ = mac("POST", "/v1/jobs/"+id+"/done", pluginToken, `{"status":1,"result":"again"}`)
		Expect(code).To(Equal(http.StatusNoContent))
		Expect(sentMessages()).To(HaveLen(2))
		Expect(structured(call("job_get", map[string]any{"id": id}))).To(HaveKeyWithValue("result", "Report written."))

		By("failing another job")
		failed := startJob()
		code, _ = mac("POST", "/v1/jobs/"+failed+"/done", pluginToken, `{"status":3,"result":""}`)
		Expect(code).To(Equal(http.StatusNoContent))
		job = structured(call("job_get", map[string]any{"id": failed}))
		Expect(job).To(And(HaveKeyWithValue("state", "failed"), HaveKeyWithValue("exit_status", Equal(json.Number("3")))))
		Expect(sentMessages()[2]).To(Equal([]string{
			"hermes", "send", "--to", "telegram", "❌ Tarefa falhou (status 3) · site\njob " + failed + "\n\n(sem resumo)",
		}))

		By("reporting an unknown job")
		code, _ = mac("POST", "/v1/jobs/0123456789abcdef0123456789abcdef/done", pluginToken, done)
		Expect(code).To(Equal(http.StatusNotFound))
		Expect(errorText(call("job_get", map[string]any{"id": "nope"}))).To(ContainSubstring("unknown job"))
	})

	It("keeps job records across a restart", func() {
		id := startJob()
		code, _ := mac("POST", "/v1/jobs/"+id+"/done", pluginToken, `{"status":0,"result":"Report written.","files":["report.pdf"]}`)
		Expect(code).To(Equal(http.StatusNoContent))
		before := structured(call("job_get", map[string]any{"id": id}))

		start(5 * time.Second)
		Expect(structured(call("job_get", map[string]any{"id": id}))).To(Equal(before))
		status := structured(call("status", nil))
		Expect(status).To(HaveKeyWithValue("mac_online", false))
		Expect(status["jobs"]).To(ConsistOf(HaveKeyWithValue("id", id)))
	})
})
