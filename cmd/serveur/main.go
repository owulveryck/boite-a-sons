// Serveur : page web qui lance extrait sur une vidéo et publie les mp3 obtenus dans
// samples/, avec un zip de l'ensemble refait à chaque ajout.
package main

import (
	"archive/zip"
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed index.html
var page []byte

const zipName = "boite-a-sons.zip"

type server struct {
	samples string // dossier publié
	extrait string // commande extrait
	ytdlp   string
	origins []string   // sites autorisés à lire samples/
	mu      sync.Mutex // une extraction à la fois
}

func main() {
	addr := flag.String("addr", "localhost:8765", "adresse d'écoute")
	samples := flag.String("samples", "samples", "dossier où publier les mp3 et le zip")
	extrait := flag.String("extrait", "extrait", "commande extrait")
	ytdlp := flag.String("yt-dlp", "yt-dlp", "commande yt-dlp")
	origins := flag.String("origines", "https://owulveryck.github.io,http://localhost:8000", "sites autorisés à importer les sons")
	flag.Parse()

	s := &server{samples: *samples, extrait: *extrait, ytdlp: *ytdlp, origins: strings.Split(*origins, ",")}
	if err := os.MkdirAll(s.samples, 0o755); err != nil {
		log.Fatal(err)
	}
	if err := s.writeZip(); err != nil {
		log.Fatal(err)
	}
	log.Printf("écoute sur %s, sons dans %s", *addr, s.samples)
	log.Fatal(http.ListenAndServe(*addr, s.handler()))
}

func (s *server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(page)
	})
	mux.HandleFunc("POST /extraire", s.extract)
	mux.HandleFunc("POST /elargir", s.widen)
	mux.HandleFunc("GET /samples/index.json", s.cors(s.index))
	mux.HandleFunc("GET /samples/", s.cors(http.StripPrefix("/samples/", http.FileServer(http.Dir(s.samples))).ServeHTTP))
	// Refuse les formulaires envoyés depuis un autre site.
	return http.NewCrossOriginProtection().Handler(mux)
}

func (s *server) cors(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Vary", "Origin")
		w.Header().Set("Cache-Control", "no-cache")
		if o := r.Header.Get("Origin"); o != "" && slices.Contains(s.origins, o) {
			w.Header().Set("Access-Control-Allow-Origin", o)
		}
		next(w, r)
	}
}

type sample struct {
	Name string    `json:"name"`
	Size int64     `json:"size"`
	Date time.Time `json:"date"`
	// Source connue : le son peut être élargi.
	Source *source `json:"source,omitempty"`
}

// source dit d'où vient un mp3 ; les temps sont en secondes.
type source struct {
	URL   string  `json:"url"`
	Start float64 `json:"debut"`
	End   float64 `json:"fin"`
}

func (s *server) sourcesPath() string {
	return filepath.Join(filepath.Dir(filepath.Clean(s.samples)), "sources.json")
}

func (s *server) sources() (map[string]source, error) {
	m := map[string]source{}
	data, err := os.ReadFile(s.sourcesPath())
	if errors.Is(err, os.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	return m, json.Unmarshal(data, &m)
}

// addSources remplace le fichier d'un coup : index le lit sans verrou.
func (s *server) addSources(added map[string]source) error {
	m, err := s.sources()
	if err != nil {
		return err
	}
	maps.Copy(m, added)
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.sourcesPath() + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.sourcesPath())
}

// list renvoie les mp3 publiés, du plus récent au plus ancien.
func (s *server) list() ([]sample, error) {
	entries, err := os.ReadDir(s.samples)
	if err != nil {
		return nil, err
	}
	sources, err := s.sources()
	if err != nil {
		return nil, err
	}
	list := []sample{}
	for _, e := range entries {
		if !e.Type().IsRegular() || filepath.Ext(e.Name()) != ".mp3" {
			continue
		}
		info, err := e.Info()
		if err != nil {
			return nil, err
		}
		item := sample{Name: e.Name(), Size: info.Size(), Date: info.ModTime()}
		if src, ok := sources[e.Name()]; ok {
			item.Source = &src
		}
		list = append(list, item)
	}
	slices.SortFunc(list, func(a, b sample) int {
		return cmp.Or(b.Date.Compare(a.Date), strings.Compare(a.Name, b.Name))
	})
	return list, nil
}

func (s *server) index(w http.ResponseWriter, r *http.Request) {
	list, err := s.list()
	if err != nil {
		log.Print(err)
		http.Error(w, "liste illisible", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

type result struct {
	Text  string   `json:"texte,omitempty"`
	Files []string `json:"fichiers,omitempty"`
	Error string   `json:"erreur,omitempty"`
	// Rien ne correspond : la page propose alors de chercher dans le texte.
	NotFound bool `json:"introuvable,omitempty"`
}

func (s *server) extract(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
	args, err := arguments(r.FormValue("url"), r.FormValue("regexp"), r.FormValue("intervalle"), r.FormValue("nom"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, result{Error: err.Error()})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reply(w, r, strings.TrimSpace(r.FormValue("url")), args)
}

// widen refait un son avec une seconde de plus au début ou à la fin.
func (s *server) widen(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
	s.mu.Lock()
	defer s.mu.Unlock()
	sources, err := s.sources()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, result{Error: err.Error()})
		return
	}
	name := r.FormValue("nom")
	src, ok := sources[name]
	if !ok {
		writeJSON(w, http.StatusNotFound, result{Error: "origine de ce son inconnue : refaites l'extraction"})
		return
	}
	switch r.FormValue("cote") {
	case "avant":
		src.Start = max(0, src.Start-1)
	case "apres":
		src.End++
	default:
		writeJSON(w, http.StatusBadRequest, result{Error: "côté invalide : avant ou apres"})
		return
	}
	s.reply(w, r, src.URL, []string{"-nom", strings.TrimSuffix(name, ".mp3"), "-t", fmt.Sprintf("%.2f-%.2f", src.Start, src.End), src.URL})
}

// reply lance extrait et envoie le résultat ; mu doit être pris.
func (s *server) reply(w http.ResponseWriter, r *http.Request, video string, args []string) {
	res, err := s.run(r.Context(), video, args)
	if err != nil {
		log.Printf("extraction %q : %v", args, err)
		res.Error = err.Error()
		writeJSON(w, http.StatusUnprocessableEntity, res)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// clipLine est ce qu'affiche extrait pour chaque passage, suivi du chemin du mp3.
var clipLine = regexp.MustCompile(`(?m)^ *([\d.]+) → +([\d.]+) .*\n +(.+\.mp3)$`)

// parseClips renvoie l'origine de chaque mp3 écrit par extrait.
func parseClips(output, video string) map[string]source {
	m := map[string]source{}
	for _, c := range clipLine.FindAllStringSubmatch(output, -1) {
		start, err1 := strconv.ParseFloat(c[1], 64)
		end, err2 := strconv.ParseFloat(c[2], 64)
		if err1 == nil && err2 == nil {
			m[filepath.Base(c[3])] = source{video, start, end}
		}
	}
	return m
}

var (
	validName = regexp.MustCompile(`^[\pL\pN][\pL\pN ,._'’-]{0,80}$`)
	validSpan = regexp.MustCompile(`^\d+(\.\d+)?-\d+(\.\d+)?$`)
)

// arguments vérifie la demande et la traduit en arguments d'extrait.
func arguments(video, expr, interval, name string) ([]string, error) {
	u, err := url.Parse(strings.TrimSpace(video))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, errors.New("URL invalide")
	}
	expr, interval, name = strings.TrimSpace(expr), strings.ReplaceAll(interval, " ", ""), strings.TrimSpace(name)
	var args []string
	if name != "" {
		if !validName.MatchString(name) {
			return nil, errors.New("nom invalide : lettres, chiffres, espaces et tirets seulement")
		}
		args = append(args, "-nom", name)
	}
	if interval != "" {
		if expr != "" {
			return nil, errors.New("donnez une expression ou un intervalle, pas les deux")
		}
		if !validSpan.MatchString(interval) {
			return nil, errors.New("intervalle invalide : attendu DÉBUT-FIN en secondes, par exemple 12.5-15")
		}
		if name == "" {
			return nil, errors.New("donnez un nom au son découpé par intervalle")
		}
		args = append(args, "-t", interval)
	}
	args = append(args, u.String())
	if expr != "" {
		if _, err := regexp.Compile(expr); err != nil {
			return nil, fmt.Errorf("expression invalide : %w", err)
		}
		args = append(args, expr)
	}
	return args, nil
}

// run lance extrait dans un dossier temporaire, puis publie les mp3 terminés.
func (s *server) run(ctx context.Context, video string, args []string) (result, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	// À côté de samples/ : le renommage reste sur le même disque.
	tmp, err := os.MkdirTemp(filepath.Dir(filepath.Clean(s.samples)), "extraction-")
	if err != nil {
		return result{}, err
	}
	defer os.RemoveAll(tmp)

	var stdout, stderr strings.Builder
	cmd := exec.CommandContext(ctx, s.extrait, append([]string{"-yt-dlp", s.ytdlp, "-o", tmp}, args...)...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Run(); err != nil {
		if strings.Contains(stderr.String(), "aucun passage trouvé") {
			return result{NotFound: true}, errors.New("aucun passage trouvé dans les sous-titres")
		}
		// Une ligne ERROR de yt-dlp explique mieux l'échec : on la montre plutôt.
		if strings.Contains(stderr.String(), "pas de sous-titres") && !strings.Contains(stderr.String(), "ERROR:") {
			return result{}, errors.New("cette vidéo n'a pas de sous-titres français : donnez un intervalle et un nom")
		}
		return result{}, fmt.Errorf("extraction impossible : %s", cmp.Or(lastLines(stderr.String(), 4), err.Error()))
	}
	files, err := filepath.Glob(filepath.Join(tmp, "*.mp3"))
	if err != nil {
		return result{}, err
	}
	if len(files) == 0 {
		return result{Text: stdout.String()}, nil
	}
	var res result
	for _, f := range files {
		name := filepath.Base(f)
		if err := os.Rename(f, filepath.Join(s.samples, name)); err != nil {
			return res, err
		}
		res.Files = append(res.Files, name)
	}
	if err := s.addSources(parseClips(stdout.String(), video)); err != nil {
		return res, err
	}
	return res, s.writeZip()
}

func lastLines(text string, n int) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "\n")
}

// writeZip refait le zip de tous les mp3 ; l'ancien reste servi jusqu'au remplacement.
func (s *server) writeZip() error {
	list, err := s.list()
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(filepath.Clean(s.samples)), "zip-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	z := zip.NewWriter(tmp)
	for _, f := range list {
		// Sans compression : le mp3 est déjà compressé.
		w, err := z.CreateHeader(&zip.FileHeader{Name: f.Name, Modified: f.Date, Method: zip.Store})
		if err != nil {
			return err
		}
		in, err := os.Open(filepath.Join(s.samples, f.Name))
		if err != nil {
			return err
		}
		_, err = io.Copy(w, in)
		in.Close()
		if err != nil {
			return err
		}
	}
	if err := z.Close(); err != nil {
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(s.samples, zipName))
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}
