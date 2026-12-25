package main

import (
	"archive/zip"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const video = "https://www.youtube.com/watch?v=x"

func TestArguments(t *testing.T) {
	for _, tc := range []struct {
		url, expr, interval, name string
		want                      []string // nil : refusé
	}{
		{video, "ne jurez", "", "", []string{video, "ne jurez"}},
		{" https://youtu.be/x ", "", "", "", []string{"https://youtu.be/x"}},
		{video, "", "1.5 - 3", "a b", []string{"-nom", "a b", "-t", "1.5-3", video}},
		{video, "", "1-3", "", nil},
		{video, "x", "1-3", "a", nil},
		{video, "(", "", "", nil},
		{video, "x", "", "../a", nil},
		{video, "x", "", "-o", nil},
		{"--exec=ls", "x", "", "", nil},
		{"file:///etc/passwd", "", "", "", nil},
		{"https:///x", "", "", "", nil},
		{"https://www.dailymotion.com/video/x", "a", "", "", []string{"https://www.dailymotion.com/video/x", "a"}},
	} {
		got, err := arguments(tc.url, tc.expr, tc.interval, tc.name)
		if (err != nil) != (tc.want == nil) || !slices.Equal(got, tc.want) {
			t.Errorf("arguments(%q, %q, %q, %q) = %q, %v", tc.url, tc.expr, tc.interval, tc.name, got, err)
		}
	}
}

func TestServer(t *testing.T) {
	dir := t.TempDir()
	// Faux extrait : écrit un mp3 dans le dossier -o si une expression est donnée.
	fake := filepath.Join(dir, "extrait")
	script := "#!/bin/sh\n[ \"$6\" = rate ] && { echo 'aucun passage trouvé ; relancez' >&2; exit 1; }\n[ -n \"$6\" ] && echo son >\"$4/$6.mp3\" && printf '   0.50 →    2.25  mots\\n          %s\\n' \"$4/$6.mp3\" && exit\necho texte\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	s := &server{samples: filepath.Join(dir, "samples"), extrait: fake, ytdlp: "yt", origins: []string{"https://app"}}
	os.Mkdir(s.samples, 0o755)
	h := s.handler()
	do := func(method, path, origin, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "https://repliques"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	form := func(expr string) string { return url.Values{"url": {video}, "regexp": {expr}}.Encode() }

	if w := do("POST", "/extraire", "https://ailleurs", form("a")); w.Code != http.StatusForbidden {
		t.Errorf("autre site : %d", w.Code)
	}
	if w := do("POST", "/extraire", "https://repliques", form("")); !strings.Contains(w.Body.String(), `"texte":"texte\n"`) {
		t.Errorf("texte : %s", w.Body)
	}
	if w := do("POST", "/extraire", "https://repliques", form("rate")); w.Code != 422 || !strings.Contains(w.Body.String(), `"introuvable":true`) {
		t.Errorf("échec : %d %s", w.Code, w.Body)
	}
	for _, e := range []string{"a", "b"} {
		if w := do("POST", "/extraire", "https://repliques", form(e)); w.Code != 200 || !strings.Contains(w.Body.String(), e+".mp3") {
			t.Errorf("extraction : %d %s", w.Code, w.Body)
		}
	}
	w := do("GET", "/samples/index.json", "https://app", "")
	var list []sample
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list) != 2 {
		t.Errorf("liste = %v, %v", list, err)
	}
	if got := w.Header().Get("Access-Control-Allow-Origin"); got != "https://app" {
		t.Errorf("CORS = %q", got)
	}
	if got := do("GET", "/samples/a.mp3", "https://ailleurs", "").Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("CORS pour un autre site = %q", got)
	}
	z, err := zip.OpenReader(filepath.Join(s.samples, zipName))
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	if len(z.File) != 2 {
		t.Errorf("zip : %d fichiers", len(z.File))
	}
	// Élargir : le faux extrait reçoit -nom et -t, on vérifie ses arguments.
	log := filepath.Join(dir, "args")
	os.WriteFile(fake, []byte("#!/bin/sh\necho \"$@\" >"+log+"\necho long >\"$4/a.mp3\"\nprintf '   0.00 →    2.25  \\n     %s\\n' \"$4/a.mp3\"\n"), 0o755)
	if w := do("POST", "/elargir", "https://repliques", "nom=a.mp3&cote=avant"); w.Code != 200 {
		t.Errorf("élargir : %d %s", w.Code, w.Body)
	}
	if got, _ := os.ReadFile(log); !strings.HasSuffix(string(got), "-nom a -t 0.00-2.25 "+video+"\n") {
		t.Errorf("arguments = %q", got)
	}
	do("POST", "/elargir", "https://repliques", "nom=a.mp3&cote=apres")
	if got, _ := os.ReadFile(log); !strings.Contains(string(got), "-t 0.00-3.25 ") {
		t.Errorf("arguments = %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(s.samples, "a.mp3")); string(got) != "long\n" {
		t.Errorf("son non remplacé : %q", got)
	}
	for body, code := range map[string]int{"nom=inconnu.mp3&cote=avant": 404, "nom=a.mp3&cote=x": 400} {
		if w := do("POST", "/elargir", "https://repliques", body); w.Code != code {
			t.Errorf("élargir %s : %d", body, w.Code)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*-*")); len(left) != 0 {
		t.Errorf("fichiers temporaires restants : %v", left)
	}
}
