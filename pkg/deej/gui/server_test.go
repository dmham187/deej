package gui

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/ioutil"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/zap"

	"github.com/omriharel/deej/pkg/deej/util"
)

type testEnv struct {
	t      *testing.T
	srv    *server
	fake   *FakeBackend
	dir    string
	config string
	client *http.Client
	writes int
	fail   error
	lock   sync.Mutex
}

func (e *testEnv) writeFile(path string, data []byte) error {
	e.lock.Lock()
	e.writes++
	fail := e.fail
	e.lock.Unlock()

	if fail != nil {
		return fail
	}

	return util.WriteFileAtomic(path, data)
}

func newEnv(t *testing.T, idle time.Duration) *testEnv {
	t.Helper()

	dir := t.TempDir()
	config := filepath.Join(dir, "config.yaml")

	if err := ioutil.WriteFile(config, []byte(readExample(t)), 0644); err != nil {
		t.Fatal(err)
	}

	env := &testEnv{t: t, dir: dir, config: config, fake: NewFakeBackend(config), client: &http.Client{Timeout: 5 * time.Second}}

	srv, err := newServer(serverOptions{
		Backend:     env.fake,
		Logger:      zap.NewNop().Sugar(),
		WriteFile:   env.writeFile,
		IdleTimeout: idle,
	})
	if err != nil {
		t.Fatal(err)
	}

	env.srv = srv
	srv.start()
	t.Cleanup(srv.stop)

	return env
}

func (e *testEnv) base() string {
	return fmt.Sprintf("http://127.0.0.1:%d", e.srv.port)
}

type reqOpts struct {
	token   string // "" = use the right one, "none" = send none
	host    string
	headers map[string]string
	body    interface{}
	noType  bool
}

func (e *testEnv) do(method, path string, o reqOpts) (*http.Response, []byte) {
	e.t.Helper()

	var body io.Reader

	if o.body != nil {
		if s, ok := o.body.(string); ok {
			body = strings.NewReader(s)
		} else {
			raw, _ := json.Marshal(o.body)
			body = bytes.NewReader(raw)
		}
	}

	req, err := http.NewRequest(method, e.base()+path, body)
	if err != nil {
		e.t.Fatal(err)
	}

	switch o.token {
	case "":
		req.Header.Set(tokenHeader, e.srv.token)
	case "none":
	default:
		req.Header.Set(tokenHeader, o.token)
	}

	if isMutating(method) && !o.noType {
		req.Header.Set("Content-Type", "application/json")
	}

	if o.host != "" {
		req.Host = o.host
	}

	for k, v := range o.headers {
		req.Header.Set(k, v)
	}

	resp, err := e.client.Do(req)
	if err != nil {
		e.t.Fatalf("%s %s: %v", method, path, err)
	}

	defer resp.Body.Close()

	data, _ := ioutil.ReadAll(resp.Body)

	return resp, data
}

func errCode(t *testing.T, data []byte) string {
	t.Helper()

	var body errorBody
	if err := json.Unmarshal(data, &body); err != nil {
		t.Fatalf("not an error body: %q", data)
	}

	return body.Error.Code
}

func (e *testEnv) readConfig() string {
	e.t.Helper()

	data, err := ioutil.ReadFile(e.config)
	if err != nil {
		e.t.Fatal(err)
	}

	return string(data)
}

// ---- security ----

func TestRequestsNeedTheToken(t *testing.T) {
	env := newEnv(t, time.Hour)

	for _, tc := range []struct{ name, token string }{{"none", "none"}, {"wrong", "0000"}, {"prefix", env.srv.token[:10]}} {
		resp, data := env.do("GET", "/api/settings", reqOpts{token: tc.token})
		if resp.StatusCode != 403 || errCode(t, data) != CodeBadToken {
			t.Errorf("%s token: status %d, body %s", tc.name, resp.StatusCode, data)
		}
	}

	if resp, _ := env.do("GET", "/api/settings", reqOpts{}); resp.StatusCode != 200 {
		t.Errorf("header token rejected: %d", resp.StatusCode)
	}

	// EventSource can't set headers, so the query parameter works too
	if resp, _ := env.do("GET", "/api/connection?token="+env.srv.token, reqOpts{token: "none"}); resp.StatusCode != 200 {
		t.Errorf("query token rejected: %d", resp.StatusCode)
	}

	// mutating endpoints too
	if resp, _ := env.do("PUT", "/api/settings", reqOpts{token: "none", body: "{}"}); resp.StatusCode != 403 {
		t.Errorf("PUT without token: %d", resp.StatusCode)
	}
}

func TestIndexNeedsTheTokenButAssetsDoNot(t *testing.T) {
	env := newEnv(t, time.Hour)

	resp, _ := env.do("GET", "/", reqOpts{token: "none"})
	if resp.StatusCode != 403 {
		t.Errorf("index without token: %d", resp.StatusCode)
	}

	resp, data := env.do("GET", "/?token="+env.srv.token, reqOpts{token: "none"})
	if resp.StatusCode != 200 || !strings.Contains(string(data), "<html") {
		t.Errorf("index with token: %d %.80s", resp.StatusCode, data)
	}

	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("index content type %q", ct)
	}

	resp, _ = env.do("GET", "/app.js", reqOpts{token: "none"})
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/javascript") {
		t.Errorf("app.js: %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}

	if resp, _ = env.do("GET", "/../config.yaml", reqOpts{token: "none"}); resp.StatusCode != 404 {
		t.Errorf("path traversal: %d", resp.StatusCode)
	}

	if resp, _ = env.do("GET", "/index.html?token="+env.srv.token, reqOpts{token: "none"}); resp.StatusCode != 404 {
		t.Errorf("/index.html is not an entry point: %d", resp.StatusCode)
	}

	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") {
		t.Errorf("missing CSP: %q", csp)
	}
}

func TestHostHeaderIsChecked(t *testing.T) {
	env := newEnv(t, time.Hour)

	port := env.srv.port

	for _, host := range []string{"evil.example", fmt.Sprintf("evil.example:%d", port), "127.0.0.1", fmt.Sprintf("127.0.0.1:%d", port+1),
		fmt.Sprintf("localhost.evil.example:%d", port)} {

		for _, path := range []string{"/api/settings", "/app.js", "/?token=" + env.srv.token} {
			resp, data := env.do("GET", path, reqOpts{host: host})
			if resp.StatusCode != 403 || errCode(t, data) != CodeBadHost {
				t.Errorf("Host %q on %s: %d %s", host, path, resp.StatusCode, data)
			}
		}
	}

	for _, host := range []string{fmt.Sprintf("127.0.0.1:%d", port), fmt.Sprintf("localhost:%d", port), fmt.Sprintf("LOCALHOST:%d", port)} {
		if resp, _ := env.do("GET", "/api/settings", reqOpts{host: host}); resp.StatusCode != 200 {
			t.Errorf("Host %q rejected: %d", host, resp.StatusCode)
		}
	}
}

func TestOriginAndFetchSiteAreChecked(t *testing.T) {
	env := newEnv(t, time.Hour)

	body := map[string]interface{}{"enabled": true}

	cases := []struct {
		name    string
		headers map[string]string
		want    int
	}{
		{"foreign origin", map[string]string{"Origin": "http://evil.example"}, 403},
		{"foreign origin same port", map[string]string{"Origin": fmt.Sprintf("http://evil.example:%d", env.srv.port)}, 403},
		{"https origin", map[string]string{"Origin": fmt.Sprintf("https://127.0.0.1:%d", env.srv.port)}, 403},
		{"null origin", map[string]string{"Origin": "null"}, 403},
		{"cross-site", map[string]string{"Sec-Fetch-Site": "cross-site"}, 403},
		{"same-site", map[string]string{"Sec-Fetch-Site": "same-site"}, 403},
		{"own origin", map[string]string{"Origin": fmt.Sprintf("http://127.0.0.1:%d", env.srv.port), "Sec-Fetch-Site": "same-origin"}, 200},
		{"own localhost origin", map[string]string{"Origin": fmt.Sprintf("http://localhost:%d", env.srv.port)}, 200},
		{"no browser headers (curl)", nil, 200},
	}

	for _, tc := range cases {
		resp, data := env.do("PUT", "/api/autostart", reqOpts{headers: tc.headers, body: body})
		if resp.StatusCode != tc.want {
			t.Errorf("%s: got %d (%s), want %d", tc.name, resp.StatusCode, data, tc.want)
		}
	}

	// reads from another site are refused too
	if resp, _ := env.do("GET", "/api/settings", reqOpts{headers: map[string]string{"Sec-Fetch-Site": "cross-site"}}); resp.StatusCode != 403 {
		t.Errorf("cross-site GET: %d", resp.StatusCode)
	}

	// writes must declare JSON, which a plain cross-site form cannot do
	if resp, data := env.do("PUT", "/api/autostart", reqOpts{noType: true, body: "{}", headers: map[string]string{"Content-Type": "text/plain"}}); resp.StatusCode != 415 {
		t.Errorf("text/plain write: %d %s", resp.StatusCode, data)
	}
}

func TestNoCORSHeaders(t *testing.T) {
	env := newEnv(t, time.Hour)

	for _, path := range []string{"/api/settings", "/app.js"} {
		resp, _ := env.do("GET", path, reqOpts{headers: map[string]string{"Origin": "http://evil.example"}})

		for name := range resp.Header {
			if strings.HasPrefix(strings.ToLower(name), "access-control-") {
				t.Errorf("%s has CORS header %s", path, name)
			}
		}
	}

	// a preflight gets neither CORS headers nor a success
	resp, _ := env.do("OPTIONS", "/api/settings", reqOpts{token: "none", headers: map[string]string{
		"Origin": "http://evil.example", "Access-Control-Request-Method": "PUT"}})

	if resp.StatusCode < 400 || resp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("preflight: %d %v", resp.StatusCode, resp.Header)
	}
}

func TestListensOnLoopbackOnly(t *testing.T) {
	env := newEnv(t, time.Hour)

	host, _, err := net.SplitHostPort(env.srv.listener.Addr().String())
	if err != nil || host != "127.0.0.1" {
		t.Fatalf("listening on %q", env.srv.listener.Addr())
	}
}

func TestTokenIsRandomAndLongAndNotLogged(t *testing.T) {
	a, b := newEnv(t, time.Hour), newEnv(t, time.Hour)

	if a.srv.token == b.srv.token || len(a.srv.token) < 64 {
		t.Errorf("tokens: %q %q", a.srv.token, b.srv.token)
	}

	if short := shortToken(a.srv.token); strings.Contains(short, a.srv.token[5:]) || len(short) > 8 {
		t.Errorf("short token %q reveals too much", short)
	}
}

// ---- settings ----

func TestSettingsRoundTripKeepsTheFile(t *testing.T) {
	env := newEnv(t, time.Hour)
	original := env.readConfig()

	resp, data := env.do("GET", "/api/settings", reqOpts{})
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, data)
	}

	var got settingsResponse
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}

	if got.Settings.SliderMapping["2"][0] != "spotify.exe" || got.Settings.BaudRate != 9600 || !got.Exists || got.Revision == "" {
		t.Fatalf("unexpected settings: %+v", got)
	}

	// saving what we got changes nothing, not even the file's modification
	resp, data = env.do("PUT", "/api/settings", reqOpts{body: map[string]interface{}{"settings": got.Settings, "base_revision": got.Revision}})
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, data)
	}

	if env.readConfig() != original || env.writes != 0 {
		t.Errorf("an unchanged save wrote the file (%d writes)", env.writes)
	}

	if _, err := os.Stat(env.config + ".bak"); err == nil {
		t.Error("an unchanged save created a backup")
	}

	// now change two things
	got.Settings.NoiseReduction = "low"
	got.Settings.SliderMapping["5"] = []string{"Speakers (Realtek)"}

	resp, data = env.do("PUT", "/api/settings", reqOpts{body: map[string]interface{}{"settings": got.Settings, "base_revision": got.Revision}})
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, data)
	}

	var saved settingsResponse
	json.Unmarshal(data, &saved)

	if saved.Revision == got.Revision {
		t.Error("the revision didn't change")
	}

	removed, added := diffLinesRaw(original, env.readConfig())
	if len(removed) != 1 || !strings.HasPrefix(removed[0], "noise_reduction: default") ||
		len(added) != 2 && len(added) != 3 {
		t.Errorf("unexpected diff:\nremoved %q\nadded %q", removed, added)
	}

	if !strings.Contains(env.readConfig(), "  5: Speakers (Realtek)") || !strings.Contains(env.readConfig(), "noise_reduction: low") {
		t.Errorf("changes missing:\n%s", env.readConfig())
	}

	// comments survived
	if !strings.Contains(env.readConfig(), "# adjust the amount of signal noise reduction") ||
		!strings.Contains(env.readConfig(), "# important: slider indexes start at 0") {
		t.Error("comments were lost")
	}
}

func diffLinesRaw(before, after string) ([]string, []string) {
	a, b := strings.Split(strings.ReplaceAll(before, "\r\n", "\n"), "\n"), strings.Split(strings.ReplaceAll(after, "\r\n", "\n"), "\n")

	seen := map[string]int{}
	for _, l := range a {
		seen[l]++
	}

	var added, removed []string

	for _, l := range b {
		if seen[l] > 0 {
			seen[l]--
		} else {
			added = append(added, l)
		}
	}

	for _, l := range a {
		if seen[l] > 0 {
			seen[l]--
			removed = append(removed, l)
		}
	}

	return removed, added
}

func TestBackupIsMadeOnceAndSelfWriteIsAnnounced(t *testing.T) {
	env := newEnv(t, time.Hour)
	original := env.readConfig()

	_, data := env.do("GET", "/api/settings", reqOpts{})

	var cur settingsResponse
	json.Unmarshal(data, &cur)

	save := func(baud int) string {
		cur.Settings.BaudRate = baud

		resp, data := env.do("PUT", "/api/settings", reqOpts{body: map[string]interface{}{"settings": cur.Settings, "base_revision": cur.Revision}})
		if resp.StatusCode != 200 {
			t.Fatalf("%d %s", resp.StatusCode, data)
		}

		var saved settingsResponse
		json.Unmarshal(data, &saved)
		cur = saved

		return saved.Revision
	}

	save(19200)

	backup, err := ioutil.ReadFile(env.config + ".bak")
	if err != nil || string(backup) != original {
		t.Fatalf("backup missing or wrong: %v", err)
	}

	save(38400)
	save(57600)

	backup, _ = ioutil.ReadFile(env.config + ".bak")
	if string(backup) != original {
		t.Error("the backup was overwritten by a later save")
	}

	// each write was announced with the hash of exactly what ended up on disk
	sums := env.fake.SelfWrites()
	if len(sums) != 3 {
		t.Fatalf("announced %d writes, want 3", len(sums))
	}

	if want := sha256.Sum256([]byte(env.readConfig())); sums[2] != want {
		t.Error("the last announced hash isn't the hash of the file")
	}

	// no temporary files left behind
	files, _ := ioutil.ReadDir(env.dir)
	for _, f := range files {
		if f.Name() != "config.yaml" && f.Name() != "config.yaml.bak" {
			t.Errorf("stray file %s", f.Name())
		}
	}
}

func TestSaveRefusesToOverwriteExternalChanges(t *testing.T) {
	env := newEnv(t, time.Hour)

	_, data := env.do("GET", "/api/settings", reqOpts{})

	var cur settingsResponse
	json.Unmarshal(data, &cur)

	// someone edits the file by hand
	edited := strings.Replace(env.readConfig(), "baud_rate: 9600", "baud_rate: 4800", 1)
	if err := ioutil.WriteFile(env.config, []byte(edited), 0644); err != nil {
		t.Fatal(err)
	}

	cur.Settings.InvertSliders = true

	resp, body := env.do("PUT", "/api/settings", reqOpts{body: map[string]interface{}{"settings": cur.Settings, "base_revision": cur.Revision}})
	if resp.StatusCode != 409 || errCode(t, body) != CodeConfigChanged {
		t.Fatalf("got %d %s", resp.StatusCode, body)
	}

	if env.readConfig() != edited {
		t.Error("the hand edit was overwritten")
	}

	// after reloading the form, the save goes through
	_, data = env.do("GET", "/api/settings", reqOpts{})
	json.Unmarshal(data, &cur)
	cur.Settings.InvertSliders = true

	if resp, body = env.do("PUT", "/api/settings", reqOpts{body: map[string]interface{}{"settings": cur.Settings, "base_revision": cur.Revision}}); resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}

	if !strings.Contains(env.readConfig(), "baud_rate: 4800") || !strings.Contains(env.readConfig(), "invert_sliders: true") {
		t.Error("the save lost the hand edit or didn't apply the change")
	}
}

func TestValidationErrorsWriteNothing(t *testing.T) {
	env := newEnv(t, time.Hour)
	original := env.readConfig()

	_, data := env.do("GET", "/api/settings", reqOpts{})

	var cur settingsResponse
	json.Unmarshal(data, &cur)

	bad := cur.Settings
	bad.BaudRate = 0
	bad.ReconnectMaxIntervalSeconds = 0
	bad.ConnectionTimeoutSeconds = -1
	bad.NoiseReduction = "extreme"
	bad.COMPort = "  "
	bad.USBIDs = []string{"303A:1001", "nonsense", "123456789:1", "ABCD:*"}
	bad.SliderMapping = map[string][]string{"0": {"ok", " "}, "x": {"a"}, "300": {"a"}, "-1": {"a"}, "2": {strings.Repeat("a", 201)}, "3": {"bad\nname"}}

	resp, body := env.do("PUT", "/api/settings", reqOpts{body: map[string]interface{}{"settings": bad, "base_revision": cur.Revision}})
	if resp.StatusCode != 400 || errCode(t, body) != CodeValidationFailed {
		t.Fatalf("got %d %s", resp.StatusCode, body)
	}

	var parsed errorBody
	json.Unmarshal(body, &parsed)

	got := map[string]string{}
	for _, f := range parsed.Error.Fields {
		got[f.Field] = f.Code
		if f.Message == "" {
			t.Errorf("field error without English text: %+v", f)
		}
	}

	want := map[string]string{
		"baud_rate": CodeBaudRateInvalid, "reconnect_max_interval_seconds": CodeReconnectInvalid,
		"connection_timeout_seconds": CodeTimeoutInvalid, "noise_reduction": CodeNoiseInvalid, "com_port": CodeCOMPortEmpty,
		"usb_ids.1": CodeUSBIDInvalid, "usb_ids.2": CodeUSBIDInvalid,
		"slider_mapping.x": CodeSliderIndexInvalid, "slider_mapping.300": CodeSliderIndexInvalid, "slider_mapping.-1": CodeSliderIndexInvalid,
		"slider_mapping.0": CodeTargetEmpty, "slider_mapping.2": CodeTargetTooLong, "slider_mapping.3": CodeTargetInvalid,
	}

	for field, code := range want {
		if got[field] != code {
			t.Errorf("field %s: got code %q, want %q", field, got[field], code)
		}
	}

	if len(got) != len(want) {
		t.Errorf("unexpected extra errors: %v", got)
	}

	if env.readConfig() != original || env.writes != 0 {
		t.Error("an invalid save touched the file")
	}

	if _, err := os.Stat(env.config + ".bak"); err == nil {
		t.Error("an invalid save created a backup")
	}
}

func TestFailedWriteLeavesTheFileIntact(t *testing.T) {
	env := newEnv(t, time.Hour)
	original := env.readConfig()

	_, data := env.do("GET", "/api/settings", reqOpts{})

	var cur settingsResponse
	json.Unmarshal(data, &cur)

	env.lock.Lock()
	env.fail = errors.New("disk full")
	env.lock.Unlock()

	cur.Settings.BaudRate = 1200

	resp, body := env.do("PUT", "/api/settings", reqOpts{body: map[string]interface{}{"settings": cur.Settings, "base_revision": cur.Revision}})
	if resp.StatusCode != 500 || errCode(t, body) != CodeWriteFailed {
		t.Fatalf("got %d %s", resp.StatusCode, body)
	}

	if env.readConfig() != original {
		t.Error("the file changed although writing failed")
	}
}

func TestUnreadableConfigIsReported(t *testing.T) {
	env := newEnv(t, time.Hour)

	ioutil.WriteFile(env.config, []byte("slider_mapping: [oops\n"), 0644)

	resp, body := env.do("GET", "/api/settings", reqOpts{})
	if resp.StatusCode != 422 || errCode(t, body) != CodeConfigUnreadable {
		t.Errorf("got %d %s", resp.StatusCode, body)
	}

	resp, body = env.do("PUT", "/api/settings", reqOpts{body: map[string]interface{}{"settings": DefaultSettings()}})
	if resp.StatusCode != 422 {
		t.Errorf("saving over a broken file must be refused, got %d %s", resp.StatusCode, body)
	}
}

func TestMissingConfigIsCreated(t *testing.T) {
	env := newEnv(t, time.Hour)

	os.Remove(env.config)

	resp, body := env.do("GET", "/api/settings", reqOpts{})

	var cur settingsResponse
	json.Unmarshal(body, &cur)

	if resp.StatusCode != 200 || cur.Exists || cur.Settings.COMPort != "auto" {
		t.Fatalf("got %d %s", resp.StatusCode, body)
	}

	cur.Settings.SliderMapping = map[string][]string{"0": {"master"}, "1": {"chrome.exe"}}

	if resp, body = env.do("PUT", "/api/settings", reqOpts{body: map[string]interface{}{"settings": cur.Settings}}); resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}

	if !strings.Contains(env.readConfig(), "1: chrome.exe") {
		t.Errorf("file not created:\n%s", env.readConfig())
	}

	if _, err := os.Stat(env.config + ".bak"); err == nil {
		t.Error("a backup of a file that didn't exist")
	}
}

// ---- other endpoints ----

func TestTargetsPortsConnectionAutostart(t *testing.T) {
	env := newEnv(t, time.Hour)

	env.fake.SetTargets(Targets{Special: []string{"master"}, Processes: []string{"Zoom.exe", "chrome.exe", "Brave.exe"}})
	env.fake.SetPorts([]Port{{Name: "COM3", USB: false}, {Name: "COM6", USB: true, VID: "303A", PID: "1001"}, {Name: "COM9", USB: true, VID: "ffff", PID: "0001"}}, nil)
	env.fake.SetConnection(ConnectionInfo{State: StateConnected, Port: "COM6", ConfiguredPort: "auto"})

	_, body := env.do("GET", "/api/targets", reqOpts{})

	var targets Targets
	json.Unmarshal(body, &targets)

	if strings.Join(targets.Processes, ",") != "Brave.exe,chrome.exe,Zoom.exe" || targets.Devices == nil {
		t.Errorf("targets: %s", body)
	}

	env.do("POST", "/api/targets/refresh", reqOpts{})

	if env.fake.Refreshes() != 1 {
		t.Error("refresh not forwarded")
	}

	_, body = env.do("GET", "/api/ports", reqOpts{})

	var ports struct{ Ports []Port }
	json.Unmarshal(body, &ports)

	if len(ports.Ports) != 3 || ports.Ports[0].Name != "COM6" || !ports.Ports[0].Likely || ports.Ports[1].Likely || ports.Ports[2].Likely {
		t.Errorf("ports: %s", body)
	}

	_, body = env.do("GET", "/api/connection", reqOpts{})

	var conn ConnectionInfo
	json.Unmarshal(body, &conn)

	if conn.State != StateConnected || conn.Port != "COM6" {
		t.Errorf("connection: %s", body)
	}

	resp, body := env.do("PUT", "/api/autostart", reqOpts{body: map[string]bool{"enabled": true}})
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"enabled":true`) {
		t.Errorf("autostart: %d %s", resp.StatusCode, body)
	}

	env.fake.SetAutostartError(errors.New("registry says no"))

	resp, body = env.do("PUT", "/api/autostart", reqOpts{body: map[string]bool{"enabled": false}})
	if resp.StatusCode != 500 || errCode(t, body) != CodeAutostartFailed {
		t.Errorf("autostart failure: %d %s", resp.StatusCode, body)
	}

	_, body = env.do("GET", "/api/autostart", reqOpts{})
	if !strings.Contains(string(body), `"supported":false`) {
		t.Errorf("autostart error not reported: %s", body)
	}
}

func TestPortsHonourConfiguredUSBIDs(t *testing.T) {
	env := newEnv(t, time.Hour)

	env.fake.SetPorts([]Port{{Name: "COM6", USB: true, VID: "303A", PID: "1001"}, {Name: "COM9", USB: true, VID: "FFFF", PID: "0001"}}, nil)

	ioutil.WriteFile(env.config, []byte("usb_ids:\n  - \"FFFF:*\"\n"), 0644)

	_, body := env.do("GET", "/api/ports", reqOpts{})

	var ports struct{ Ports []Port }
	json.Unmarshal(body, &ports)

	if ports.Ports[0].Name != "COM9" || !ports.Ports[0].Likely || ports.Ports[1].Likely {
		t.Errorf("configured usb_ids ignored: %s", body)
	}
}

func TestCalibrationEndpoints(t *testing.T) {
	env := newEnv(t, time.Hour)
	env.fake.SetWizardStepGap(5 * time.Millisecond)

	// needs a controller
	resp, body := env.do("POST", "/api/calibration/start", reqOpts{})
	if resp.StatusCode != 409 || errCode(t, body) != CodeNotConnected {
		t.Errorf("start while disconnected: %d %s", resp.StatusCode, body)
	}

	env.fake.SetConnection(ConnectionInfo{State: StateConnected})

	if resp, body = env.do("POST", "/api/calibration/start", reqOpts{}); resp.StatusCode != 202 {
		t.Fatalf("start: %d %s", resp.StatusCode, body)
	}

	if resp, body = env.do("POST", "/api/calibration/start", reqOpts{}); resp.StatusCode != 409 || errCode(t, body) != CodeBusy {
		t.Errorf("second start: %d %s", resp.StatusCode, body)
	}

	if resp, body = env.do("POST", "/api/calibration/reset", reqOpts{}); resp.StatusCode != 409 {
		t.Errorf("reset while running: %d %s", resp.StatusCode, body)
	}

	waitFor(t, "wizard to finish", func() bool {
		_, body := env.do("GET", "/api/calibration", reqOpts{})
		return strings.Contains(string(body), `"running":false`) && strings.Contains(string(body), `"calibrated":[0,1,2,3]`)
	})

	if resp, body = env.do("POST", "/api/calibration/reset", reqOpts{}); resp.StatusCode != 200 || !strings.Contains(string(body), `"calibrated":[]`) {
		t.Errorf("reset: %d %s", resp.StatusCode, body)
	}

	env.fake.SetWizardStepGap(time.Hour)
	env.do("POST", "/api/calibration/start", reqOpts{})
	env.do("POST", "/api/calibration/cancel", reqOpts{})

	waitFor(t, "wizard to cancel", func() bool {
		_, body := env.do("GET", "/api/calibration", reqOpts{})
		return strings.Contains(string(body), `"running":false`) && strings.Contains(string(body), `"cancelled"`)
	})
}

func TestUnknownRoutesAndMethods(t *testing.T) {
	env := newEnv(t, time.Hour)

	if resp, body := env.do("GET", "/api/nope", reqOpts{}); resp.StatusCode != 404 || errCode(t, body) != CodeNotFound {
		t.Errorf("unknown route: %d %s", resp.StatusCode, body)
	}

	if resp, body := env.do("DELETE", "/api/settings", reqOpts{}); resp.StatusCode != 405 || errCode(t, body) != CodeMethodNotAllowed {
		t.Errorf("wrong method: %d %s", resp.StatusCode, body)
	}

	big := `{"settings": {"com_port": "` + strings.Repeat("x", 2<<20) + `"}}`
	if resp, _ := env.do("PUT", "/api/settings", reqOpts{body: big}); resp.StatusCode != 400 {
		t.Errorf("oversized body: %d", resp.StatusCode)
	}

	if resp, body := env.do("PUT", "/api/settings", reqOpts{body: "{not json"}); resp.StatusCode != 400 || errCode(t, body) != CodeBadRequest {
		t.Errorf("bad json: %d %s", resp.StatusCode, body)
	}
}

// ---- events ----

type sseClient struct {
	t      *testing.T
	resp   *http.Response
	events chan sseEvent
}

type sseEvent struct{ name, data string }

func (e *testEnv) openSSE() *sseClient {
	e.t.Helper()

	req, _ := http.NewRequest("GET", e.base()+"/api/events?token="+e.srv.token, nil)

	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		e.t.Fatal(err)
	}

	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		e.t.Fatalf("events: %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}

	c := &sseClient{t: e.t, resp: resp, events: make(chan sseEvent, 1000)}

	go func() {
		reader := bufio.NewReader(resp.Body)
		var name string

		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				close(c.events)
				return
			}

			line = strings.TrimRight(line, "\r\n")

			switch {
			case strings.HasPrefix(line, "event: "):
				name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				c.events <- sseEvent{name, strings.TrimPrefix(line, "data: ")}
			}
		}
	}()

	e.t.Cleanup(func() { resp.Body.Close() })

	return c
}

func (c *sseClient) next(name string, timeout time.Duration) (string, bool) {
	deadline := time.After(timeout)

	for {
		select {
		case ev, ok := <-c.events:
			if !ok {
				return "", false
			}

			if ev.name == name {
				return ev.data, true
			}

		case <-deadline:
			return "", false
		}
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)

	for time.Now().Before(deadline) {
		if cond() {
			return
		}

		time.Sleep(5 * time.Millisecond)
	}

	t.Fatalf("timed out waiting for %s", what)
}

func TestEventsStreamStateAndSliders(t *testing.T) {
	env := newEnv(t, time.Hour)
	sse := env.openSSE()

	// the current state arrives first
	for _, name := range []string{EventConnection, EventCalibration, EventConfig} {
		if _, ok := sse.next(name, 2*time.Second); !ok {
			t.Fatalf("no initial %s event", name)
		}
	}

	env.fake.SetConnection(ConnectionInfo{State: StateConnected, Port: "COM6"})

	data, ok := sse.next(EventConnection, 2*time.Second)
	if !ok || !strings.Contains(data, `"COM6"`) {
		t.Fatalf("connection event: %q %v", data, ok)
	}

	// slider values only flow while someone listens
	waitFor(t, "slider subscription", func() bool { return env.fake.SliderSubscribers() == 1 })

	env.fake.PublishSliders(SliderSample{Raw: []int{10, 1000}, Percent: []float64{0.01, 0.97}})

	data, ok = sse.next("sliders", 2*time.Second)
	if !ok || !strings.Contains(data, `"raw":[10,1000]`) {
		t.Fatalf("slider event: %q %v", data, ok)
	}

	// a reload of the config is announced with the revision of the file
	env.fake.EmitConfigReloaded()

	data, ok = sse.next(EventConfig, 2*time.Second)
	if !ok || !strings.Contains(data, revisionOf([]byte(env.readConfig()))) {
		t.Fatalf("config event: %q %v", data, ok)
	}

	// closing the page ends the subscriptions
	sse.resp.Body.Close()

	waitFor(t, "slider subscription to end", func() bool { return env.fake.SliderSubscribers() == 0 })
}

func TestStalledEventClientDoesNotBlockTheProducer(t *testing.T) {
	env := newEnv(t, time.Hour)

	// a client that sends the request and then never reads a byte
	conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", env.srv.port))
	if err != nil {
		t.Fatal(err)
	}

	defer conn.Close()

	fmt.Fprintf(conn, "GET /api/events?token=%s HTTP/1.1\r\nHost: 127.0.0.1:%d\r\n\r\n", env.srv.token, env.srv.port)

	waitFor(t, "stalled client to register", func() bool { return env.srv.hub.count() == 1 })

	// and a healthy client next to it
	healthy := env.openSSE()

	waitFor(t, "slider subscription", func() bool { return env.fake.SliderSubscribers() == 1 })

	done := make(chan struct{})

	go func() {
		defer close(done)

		// far more than any socket buffer holds
		big := make([]int, 2000)
		for i := 0; i < 5000; i++ {
			env.fake.PublishSliders(SliderSample{Raw: big, Percent: make([]float64, 2000)})
			env.fake.SetConnection(ConnectionInfo{State: StateConnected, Port: fmt.Sprintf("COM%d", i)})
		}
	}()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the producer is stuck behind a client that does not read")
	}

	// the healthy client still gets the latest state
	deadline := time.After(5 * time.Second)
	for {
		data, ok := healthy.next(EventConnection, 5*time.Second)
		if !ok {
			t.Fatal("healthy client got nothing")
		}

		if strings.Contains(data, `"COM4999"`) {
			break
		}

		select {
		case <-deadline:
			t.Fatal("healthy client never saw the final state")
		default:
		}
	}

	// and the API still answers
	if resp, _ := env.do("GET", "/api/connection", reqOpts{}); resp.StatusCode != 200 {
		t.Error("API blocked")
	}
}

func TestHubPublishNeverBlocks(t *testing.T) {
	h := newHub(nil)
	client, unsubscribe := h.subscribe(nil)

	defer unsubscribe()

	start := time.Now()

	for i := 0; i < 200000; i++ {
		h.publish("sliders", map[string]int{"n": i})
	}

	if time.Since(start) > 5*time.Second {
		t.Fatal("publishing to a client that never reads is slow")
	}

	// only the latest value per event name is kept, so memory stays bounded
	msgs := client.take()
	if len(msgs) != 1 || !strings.Contains(string(msgs[0].data), "199999") {
		t.Errorf("got %d messages, last %q", len(msgs), msgs)
	}
}

func TestHubReportsFirstAndLastClient(t *testing.T) {
	var states []bool

	var lock sync.Mutex

	h := newHub(func(active bool) {
		lock.Lock()
		states = append(states, active)
		lock.Unlock()
	})

	_, u1 := h.subscribe(nil)
	_, u2 := h.subscribe(nil)
	u1()
	u1()
	u2()

	lock.Lock()
	defer lock.Unlock()

	if fmt.Sprint(states) != "[true false]" {
		t.Errorf("activity callbacks: %v", states)
	}
}

// ---- lifecycle ----

func TestIdleServerShutsDown(t *testing.T) {
	env := newEnv(t, 150*time.Millisecond)
	addr := env.srv.listener.Addr().String()

	// requests keep it alive
	for i := 0; i < 5; i++ {
		time.Sleep(60 * time.Millisecond)

		if resp, _ := env.do("POST", "/api/ping", reqOpts{}); resp.StatusCode != 204 {
			t.Fatalf("ping: %d", resp.StatusCode)
		}
	}

	select {
	case <-env.srv.stopped():
		t.Fatal("stopped although it was in use")
	default:
	}

	// an open event stream does not count as use
	sse := env.openSSE()

	select {
	case <-env.srv.stopped():
	case <-time.After(5 * time.Second):
		t.Fatal("did not stop when idle")
	}

	// the stream was closed and nothing listens anymore
	if _, ok := sse.next("never", time.Second); ok {
		t.Error("unexpected event")
	}

	waitFor(t, "listener to close", func() bool {
		conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			conn.Close()
			return false
		}

		return true
	})
}

func TestManagerStartsOnDemandAndStops(t *testing.T) {
	fake := NewFakeBackend(filepath.Join(t.TempDir(), "config.yaml"))

	var opened []string

	m := NewManager(fake, Options{
		WriteFile:   util.WriteFileAtomic,
		IdleTimeout: 200 * time.Millisecond,
		OpenBrowser: func(url string) error { opened = append(opened, url); return nil },
	})

	if m.Running() || fake.EventSubscribers() != 0 {
		t.Fatal("must not run or subscribe before it is asked to")
	}

	if err := m.Open(); err != nil {
		t.Fatal(err)
	}

	if !m.Running() || len(opened) != 1 || !strings.HasPrefix(opened[0], "http://127.0.0.1:") || !strings.Contains(opened[0], "/?token=") {
		t.Fatalf("opened %v", opened)
	}

	// a second click reuses the server
	if err := m.Open(); err != nil || len(opened) != 2 || opened[0] != opened[1] {
		t.Errorf("second open: %v %v", err, opened)
	}

	if fake.EventSubscribers() != 1 {
		t.Errorf("event subscribers: %d", fake.EventSubscribers())
	}

	waitFor(t, "idle stop", func() bool { return !m.Running() })

	// stopped means unsubscribed
	waitFor(t, "unsubscribe", func() bool { return fake.EventSubscribers() == 0 })

	// the next click starts a fresh server with a new token
	if err := m.Open(); err != nil {
		t.Fatal(err)
	}

	if opened[2] == opened[0] {
		t.Error("the second server reused the old URL and token")
	}

	m.Close()

	if m.Running() || m.URL() != "" {
		t.Error("Close didn't stop the server")
	}

	m.Close()
}

func TestManagerReportsBrowserFailure(t *testing.T) {
	m := NewManager(NewFakeBackend(filepath.Join(t.TempDir(), "config.yaml")), Options{
		WriteFile:   util.WriteFileAtomic,
		OpenBrowser: func(string) error { return errors.New("no browser") },
	})

	defer m.Close()

	if err := m.Open(); err == nil {
		t.Error("expected the browser error")
	}
}
