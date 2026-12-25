// Extrait : télécharge l'audio et les sous-titres d'une vidéo, puis découpe en mp3
// chaque passage dont le texte correspond à une expression régulière. Les fichiers
// téléchargés restent en cache : on lit d'abord le texte, puis on découpe hors ligne.
package main

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

func main() {
	log.SetFlags(0)
	out := flag.String("o", ".", "dossier de sortie")
	lang := flag.String("lang", "fr", "langue des sous-titres")
	before := flag.Float64("avant", 0, "secondes à ajouter au début de chaque extrait")
	after := flag.Float64("apres", 0, "secondes à ajouter à la fin de chaque extrait")
	dry := flag.Bool("n", false, "affiche les passages trouvés sans les découper")
	at := flag.String("t", "", "découpe DÉBUT-FIN (en secondes), sans passer par les sous-titres")
	title := flag.String("nom", "", "nom du fichier mp3, sans extension (un seul passage attendu)")
	ytdlp := flag.String("yt-dlp", "yt-dlp", "commande yt-dlp à utiliser")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage : extrait [options] URL [REGEXP]\nSans REGEXP, affiche le texte horodaté.")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() < 1 || flag.NArg() > 2 {
		flag.Usage()
		os.Exit(2)
	}
	var re *regexp.Regexp
	if flag.NArg() == 2 {
		var err error
		if re, err = compile(flag.Arg(1)); err != nil {
			log.Fatal(err)
		}
	}

	if *at != "" {
		if re != nil {
			log.Fatal("-t et REGEXP s'excluent")
		}
		s, err := parseSpan(*at)
		if err != nil {
			log.Fatal(err)
		}
		audio, _, err := download(*ytdlp, flag.Arg(0), "")
		if err != nil {
			log.Fatal(err)
		}
		save(audio, *out, *title, clip{span: s}, *dry)
		return
	}

	audio, subs, err := download(*ytdlp, flag.Arg(0), *lang)
	if err != nil {
		log.Fatal(err)
	}
	data, err := os.ReadFile(subs)
	if err != nil {
		log.Fatal(err)
	}
	parse := parseCues
	if filepath.Ext(subs) == ".json3" {
		parse = parseSubs
	}
	words, err := parse(data)
	if err != nil {
		log.Fatal(err)
	}
	if re == nil {
		printText(words)
		return
	}
	clips := find(words, re)
	if len(clips) == 0 {
		log.Fatal("aucun passage trouvé ; relancez sans expression régulière pour voir le texte")
	}
	if *title != "" && len(clips) > 1 {
		for _, c := range clips {
			log.Printf("%7.2f → %7.2f  %s", c.start, c.end, c.text)
		}
		log.Fatal("-nom : plusieurs passages trouvés, précisez l'expression régulière")
	}
	silences, err := detectSilences(audio)
	if err != nil {
		log.Fatal(err)
	}
	for _, c := range clips {
		c = snap(c, silences)
		c.start = max(0, c.start-*before)
		c.end += *after
		if c.end <= c.start {
			log.Fatalf("extrait vide à %.1f s : vérifiez -avant et -apres", c.start)
		}
		save(audio, *out, *title, c, *dry)
	}
}

// save découpe le passage dans le dossier out, ou l'affiche seulement si dry.
func save(audio, out, title string, c clip, dry bool) {
	if title == "" {
		title = fmt.Sprintf("%s-%.1fs", slug(c.text), c.start)
	}
	name := filepath.Join(out, title+".mp3")
	fmt.Printf("%7.2f → %7.2f  %s\n", c.start, c.end, c.text)
	if dry {
		return
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		log.Fatal(err)
	}
	if err := cut(audio, name, c); err != nil {
		log.Fatal(err)
	}
	fmt.Println("                    ", name)
}

// download renvoie les chemins de l'audio et des sous-titres, gardés en cache.
// Sans langue, seul l'audio est téléchargé.
func download(ytdlp, video, lang string) (audio, subs string, err error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", "", err
	}
	dir := filepath.Join(cache, "boite-a-sons", fmt.Sprintf("%x", sha256.Sum256([]byte(video)))[:16])
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", "", err
	}
	run := func(args ...string) error {
		args = append(args, "--no-progress", "--no-playlist", "--playlist-items", "1", "-o", filepath.Join(dir, "audio.%(ext)s"), "--", video)
		cmd := exec.Command(ytdlp, args...)
		cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
		return cmd.Run()
	}

	// Ne rien redemander au réseau si l'une des pistes est déjà en cache.
	if lang != "" {
		subs = findSubs(dir, lang)
		// La piste « -orig » de YouTube est la transcription automatique, horodatée mot par
		// mot ; à défaut, on prend les sous-titres de la langue demandée. Les autres sites
		// nomment la langue de diverses façons (fr, fr-FR, fra...).
		passes := []string{lang + "-orig", lang}
		if !isYouTube(video) {
			passes = []string{lang + ".*"}
			if lang == "fr" {
				passes[0] += ",fra,fre"
			}
		}
		for _, l := range passes {
			if subs != "" {
				break
			}
			err = run("--skip-download", "--ignore-no-formats-error", "--write-subs", "--write-auto-subs", "--sub-langs", l, "--sub-format", "json3/vtt/srt/best")
			if errors.Is(err, exec.ErrNotFound) {
				return "", "", err
			}
			subs = findSubs(dir, lang)
		}
		if subs == "" {
			return "", "", fmt.Errorf("pas de sous-titres « %s » récupérés : la vidéo n'en a pas (découpez avec -t), ou yt-dlp est trop ancien (pipx install \"yt-dlp[default]\", puis -yt-dlp ~/.local/bin/yt-dlp)", lang)
		}
	}

	if audio = findAudio(dir); audio == "" {
		if err := run("-f", "bestaudio/best"); err != nil {
			return "", "", fmt.Errorf("téléchargement de l'audio : %w", err)
		}
		if audio = findAudio(dir); audio == "" {
			return "", "", errors.New("yt-dlp n'a produit aucun fichier audio")
		}
	}
	return audio, subs, nil
}

func isYouTube(address string) bool {
	u, err := url.Parse(address)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "youtu.be" || host == "youtube.com" || strings.HasSuffix(host, ".youtube.com")
}

// findSubs choisit la meilleure piste en cache : la transcription d'origine, puis la
// langue exacte, puis ses variantes. Les sous-titres « forced » sont très partiels.
func findSubs(dir, lang string) string {
	files, _ := filepath.Glob(filepath.Join(dir, "audio.*.*"))
	best, bestRank := "", 4
	for _, f := range files {
		ext := filepath.Ext(f)
		if ext != ".json3" && ext != ".vtt" && ext != ".srt" || !nonEmpty(f) {
			continue
		}
		track := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(f), "audio."), ext)
		rank := 2
		switch {
		case track == lang+"-orig":
			rank = 0
		case track == lang:
			rank = 1
		case strings.Contains(track, "forced"):
			rank = 3
		case !strings.HasPrefix(track, lang) && !(lang == "fr" && track == "fre"):
			continue // autre langue
		}
		if rank < bestRank {
			best, bestRank = f, rank
		}
	}
	return best
}

func nonEmpty(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Size() > 0
}

func findAudio(dir string) string {
	files, _ := filepath.Glob(filepath.Join(dir, "audio.*"))
	for _, f := range files {
		switch filepath.Ext(f) {
		case ".json3", ".vtt", ".srt", ".ttml", ".ass", ".part", ".ytdl":
		default:
			return f
		}
	}
	return ""
}

var silenceLine = regexp.MustCompile(`silence_(start|end): (-?[\d.]+)`)

func detectSilences(audio string) ([]span, error) {
	var stderr bytes.Buffer
	cmd := exec.Command("ffmpeg", "-hide_banner", "-nostdin", "-nostats", "-i", audio, "-vn", "-af", "silencedetect=n=-35dB:d=0.2", "-f", "null", "-")
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("ffmpeg : %w\n%s", err, stderr.String())
	}
	var silences []span
	var start float64
	for _, m := range silenceLine.FindAllStringSubmatch(stderr.String(), -1) {
		t, err := strconv.ParseFloat(m[2], 64)
		if err != nil {
			return nil, err
		}
		if m[1] == "start" {
			start = t
		} else {
			silences = append(silences, span{start, t})
		}
	}
	return silences, nil
}

func cut(audio, name string, c clip) error {
	const fade = 0.03 // évite les clics aux coupures
	d := c.end - c.start
	filter := fmt.Sprintf("afade=t=in:d=%g,afade=t=out:st=%.3f:d=%g", fade, max(0, d-fade), fade)
	cmd := exec.Command("ffmpeg", "-y", "-nostdin", "-loglevel", "error",
		"-ss", fmt.Sprintf("%.3f", c.start), "-t", fmt.Sprintf("%.3f", d), "-i", audio,
		"-vn", "-af", filter, "-ac", "2", "-q:a", "0", "file:"+name)
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("découpe de %s : %w", name, err)
	}
	return nil
}

func printText(words []word) {
	for i := 0; i < len(words); i += 10 {
		var line []string
		for _, w := range words[i:min(i+10, len(words))] {
			line = append(line, w.text)
		}
		fmt.Printf("%7.2f  %s\n", words[i].start, strings.Join(line, " "))
	}
}
