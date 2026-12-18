// Command dispatcher is the tarkan agent dispatcher.
// v0 shows actor templates with their golden snapshots and the last nightly build.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"html/template"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	ateapi "go.ate.dev/substrate/api/ateapi/v1"
	"go.ate.dev/substrate/internal/ateclient"
)

type templateInfo struct {
	Name      string    `json:"name"`
	GoldenTag string    `json:"goldenTag"`
	Error     string    `json:"error,omitempty"`
	Created   time.Time `json:"created"`
	Current   bool      `json:"current"`
}

// lastBuild mirrors state/last-build.json written by bin/nightly.sh.
type lastBuild struct {
	Status   string `json:"status"`
	Step     string `json:"step"`
	RC       int    `json:"rc"`
	Started  string `json:"started"`
	Finished string `json:"finished"`
	Template string `json:"template"`
	Commit   string `json:"commit"`
	Digest   string `json:"digest"`
}

// ateConn holds an ateapi client and replaces it before its minted token
// (valid 1h) expires, or after an auth or transport error such as a broken
// port-forward.
type ateConn struct {
	mu      sync.Mutex
	cli     *ateclient.Client
	created time.Time
}

const connMaxAge = 50 * time.Minute

func (c *ateConn) get() (ateapi.ControlClient, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cli != nil && time.Since(c.created) < connMaxAge {
		return c.cli, nil
	}
	if c.cli != nil {
		c.cli.Close()
		c.cli = nil
	}
	// Empty endpoint: port-forward to ate-api-server like kubectl ate does.
	cli, err := ateclient.NewClient(context.Background(), "", "", "", "", false)
	if err != nil {
		return nil, err
	}
	c.cli, c.created = cli, time.Now()
	return cli, nil
}

// reset drops the client after an auth or transport error, so the next call
// reconnects.
func (c *ateConn) reset(err error) {
	switch status.Code(err) {
	case codes.Unauthenticated, codes.Unavailable:
	default:
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cli != nil {
		c.cli.Close()
		c.cli = nil
	}
}

type server struct {
	ate      *ateConn
	atespace string
	stateDir string
}

func (s *server) templates(ctx context.Context) ([]templateInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ate, err := s.ate.get()
	if err != nil {
		return nil, err
	}
	resp, err := ate.ListActorTemplates(ctx, &ateapi.ListActorTemplatesRequest{Atespace: s.atespace})
	if err != nil {
		s.ate.reset(err)
		return nil, err
	}
	current, _ := os.ReadFile(filepath.Join(s.stateDir, "current-template"))
	var out []templateInfo
	for _, t := range resp.GetActorTemplates() {
		gss := t.GetStatus().GetGoldenSnapshotStatus()
		out = append(out, templateInfo{
			Name:      t.GetMetadata().GetName(),
			GoldenTag: gss.GetGoldenTag().GetName(),
			Error:     gss.GetErrorMessage(),
			Created:   t.GetMetadata().GetCreateTime().AsTime().Local(),
			Current:   t.GetMetadata().GetName() == strings.TrimSpace(string(current)),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	return out, nil
}

func (s *server) lastBuild() (*lastBuild, error) {
	b, err := os.ReadFile(filepath.Join(s.stateDir, "last-build.json"))
	if err != nil {
		return nil, err
	}
	var lb lastBuild
	if err := json.Unmarshal(b, &lb); err != nil {
		return nil, err
	}
	return &lb, nil
}

func writeJSON(w http.ResponseWriter, v any, err error) {
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		v = map[string]string{"error": err.Error()}
	}
	json.NewEncoder(w).Encode(v)
}

var indexTmpl = template.Must(template.New("index").Parse(`<!doctype html>
<meta charset="utf-8">
<meta http-equiv="refresh" content="30">
<title>tarkan</title>
<style>
body{font:14px system-ui;margin:2em}
table{border-collapse:collapse}
td,th{padding:4px 12px;border-bottom:1px solid #ddd;text-align:left}
.ok{color:#080}.failed{color:#c00}
</style>
<h1>tarkan</h1>

<h2>Last nightly build</h2>
{{with .Build}}
<p class="{{.Status}}"><b>{{.Status}}</b> &middot; {{.Step}}</p>
<p>{{.Started}} &rarr; {{.Finished}}<br>
commit <code>{{.Commit}}</code> &middot; template <code>{{.Template}}</code></p>
{{else}}<p class="failed">{{.BuildErr}}</p>{{end}}

<h2>Templates</h2>
{{if .TemplatesErr}}<p class="failed">{{.TemplatesErr}}</p>{{end}}
<table>
<tr><th></th><th>name</th><th>golden</th><th>created</th></tr>
{{range .Templates}}
<tr>
<td>{{if .Current}}&#9733;{{end}}</td>
<td>{{.Name}}</td>
<td>{{if .Error}}<span class="failed">ERROR: {{.Error}}</span>{{else if .GoldenTag}}<span class="ok">ready</span>{{else}}building&hellip;{{end}}</td>
<td>{{.Created.Format "2006-01-02 15:04"}}</td>
</tr>
{{end}}
</table>
`))

func (s *server) handleIndex(w http.ResponseWriter, r *http.Request) {
	data := struct {
		Build        *lastBuild
		BuildErr     string
		Templates    []templateInfo
		TemplatesErr string
	}{}
	var err error
	if data.Build, err = s.lastBuild(); err != nil {
		data.BuildErr = err.Error()
	}
	if data.Templates, err = s.templates(r.Context()); err != nil {
		data.TemplatesErr = err.Error()
	}
	if err := indexTmpl.Execute(w, data); err != nil {
		log.Printf("render index: %v", err)
	}
}

func main() {
	addr := flag.String("addr", "127.0.0.1:8100", "listen address")
	atespace := flag.String("atespace", "tarkan", "atespace of the agents")
	stateDir := flag.String("state", filepath.Join(os.Getenv("HOME"), "projects/tarkan/state"), "directory nightly.sh writes to")
	flag.Parse()

	s := &server{ate: &ateConn{}, atespace: *atespace, stateDir: *stateDir}
	if _, err := s.ate.get(); err != nil {
		log.Fatalf("connect ateapi: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.handleIndex)
	mux.HandleFunc("GET /api/templates", func(w http.ResponseWriter, r *http.Request) {
		t, err := s.templates(r.Context())
		writeJSON(w, t, err)
	})
	mux.HandleFunc("GET /api/last-build", func(w http.ResponseWriter, r *http.Request) {
		b, err := s.lastBuild()
		writeJSON(w, b, err)
	})

	log.Printf("listening on %s", *addr)
	log.Fatal(http.ListenAndServe(*addr, mux))
}
