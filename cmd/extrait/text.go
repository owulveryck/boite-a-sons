package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// Les temps sont en secondes.
type span struct{ start, end float64 }

type word struct {
	span
	text string
}

type clip struct {
	span
	last float64 // début du dernier mot
	text string
}

// maxWord borne la durée d'un mot suivi d'un blanc dans les sous-titres.
const maxWord = 1.5

// parseSubs lit le format json3 de YouTube. La transcription automatique a un segment
// par mot.
func parseSubs(data []byte) ([]word, error) {
	var doc struct {
		Events []struct {
			Start    float64 `json:"tStartMs"`
			Duration float64 `json:"dDurationMs"`
			Segs     []struct {
				Text   string  `json:"utf8"`
				Offset float64 `json:"tOffsetMs"`
			} `json:"segs"`
		} `json:"events"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("sous-titres illisibles : %w", err)
	}
	var words []word
	for _, e := range doc.Events {
		for i, s := range e.Segs {
			text := strings.TrimSpace(s.Text)
			if strings.HasPrefix(text, "[") && strings.HasSuffix(text, "]") {
				continue // [Musique], [Applaudissements]...
			}
			start, end := e.Start+s.Offset, e.Start+e.Duration
			if i+1 < len(e.Segs) && e.Segs[i+1].Offset > s.Offset {
				end = e.Start + e.Segs[i+1].Offset
			}
			words = spread(words, text, start/1000, end/1000)
		}
	}
	return trim(words), nil
}

var (
	cueTime = regexp.MustCompile(`^(?:(\d+):)?(\d+):(\d+)[.,](\d+)\s+-->\s+(?:(\d+):)?(\d+):(\d+)[.,](\d+)`)
	cueTag  = regexp.MustCompile(`<[^>]*>|\{\\[^}]*\}`)
)

// parseCues lit les formats VTT et SRT des autres sites, horodatés à la ligne.
func parseCues(data []byte) ([]word, error) {
	var words []word
	var start, end float64
	var lines []string
	inCue, found, previous := false, false, ""
	flush := func() {
		text := strings.TrimSpace(html.UnescapeString(cueTag.ReplaceAllString(strings.Join(lines, " "), "")))
		// Une ligne à cheval sur deux morceaux de la vidéo est parfois répétée.
		key := fmt.Sprint(start, text)
		if inCue && key != previous && !(strings.HasPrefix(text, "[") && strings.HasSuffix(text, "]")) {
			words = spread(words, text, start, end)
			previous = key
		}
		inCue, lines = false, nil
	}
	for line := range strings.Lines(string(data)) {
		line = strings.TrimSpace(line)
		if m := cueTime.FindStringSubmatch(line); m != nil {
			flush()
			start, end = seconds(m[1:5]), seconds(m[5:9])
			inCue, found = true, true
		} else if line == "" {
			flush()
		} else if inCue {
			lines = append(lines, line)
		}
	}
	flush()
	if !found {
		return nil, errors.New("sous-titres illisibles : aucun horaire trouvé")
	}
	return trim(words), nil
}

// seconds convertit heures (facultatives), minutes, secondes et décimales.
func seconds(parts []string) float64 {
	h, _ := strconv.ParseFloat(parts[0], 64)
	m, _ := strconv.ParseFloat(parts[1], 64)
	s, _ := strconv.ParseFloat(parts[2]+"."+parts[3], 64)
	return h*3600 + m*60 + s
}

// spread répartit la durée du texte entre ses mots, selon leur longueur.
func spread(words []word, text string, start, end float64) []word {
	fields := strings.Fields(text)
	perByte := max(0, end-start) / float64(max(1, len(strings.Join(fields, ""))))
	for _, f := range fields {
		next := start + perByte*float64(len(f))
		words = append(words, word{span{start, next}, f})
		start = next
	}
	return words
}

// trim borne la fin de chaque mot.
func trim(words []word) []word {
	for i := range words {
		w := &words[i]
		// Les lignes de la transcription automatique se chevauchent.
		if i+1 < len(words) && words[i+1].start > w.start {
			w.end = min(w.end, words[i+1].start)
		}
		w.end = min(w.end, w.start+maxWord)
	}
	return words
}

var accents = strings.NewReplacer(
	"à", "a", "â", "a", "ä", "a", "ç", "c", "é", "e", "è", "e", "ê", "e", "ë", "e",
	"î", "i", "ï", "i", "ô", "o", "ö", "o", "ù", "u", "û", "u", "ü", "u", "ÿ", "y", "œ", "oe", "æ", "ae",
	"À", "A", "Â", "A", "Ä", "A", "Ç", "C", "É", "E", "È", "E", "Ê", "E", "Ë", "E",
	"Î", "I", "Ï", "I", "Ô", "O", "Ö", "O", "Ù", "U", "Û", "U", "Ü", "U", "Ÿ", "Y", "Œ", "OE", "Æ", "AE",
	"’", "'")

// compile ignore la casse et les accents, comme find.
func compile(expr string) (*regexp.Regexp, error) {
	return regexp.Compile("(?i)" + accents.Replace(expr))
}

// find cherche dans tout le texte, mots séparés par une espace, et renvoie des mots entiers.
func find(words []word, re *regexp.Regexp) []clip {
	var text strings.Builder
	var owner []int // mot auquel appartient chaque octet ; l'espace suit son mot
	for i, w := range words {
		text.WriteString(accents.Replace(w.text) + " ")
		for len(owner) < text.Len() {
			owner = append(owner, i)
		}
	}
	s := text.String()
	var clips []clip
	for _, m := range re.FindAllStringIndex(s, -1) {
		// Les espaces aux bords ne doivent pas entraîner le mot voisin.
		for m[0] < m[1] && s[m[0]] == ' ' {
			m[0]++
		}
		for m[1] > m[0] && s[m[1]-1] == ' ' {
			m[1]--
		}
		if m[0] == m[1] {
			continue
		}
		first, last := owner[m[0]], owner[m[1]-1]
		var matched []string
		for _, w := range words[first : last+1] {
			matched = append(matched, w.text)
		}
		clips = append(clips, clip{
			span: span{words[first].start, words[last].end},
			last: words[last].start,
			text: strings.Join(matched, " "),
		})
	}
	return clips
}

// snap cale les bords sur les silences voisins, car l'horodatage des sous-titres est
// approximatif. Sans silence proche, les bords restent ceux des sous-titres.
func snap(c clip, silences []span) clip {
	start, end := c.start, c.end
	best := math.Inf(1)
	for _, s := range silences {
		if d := math.Abs(s.end - c.start); s.end > c.start-0.5 && s.end < min(c.start+0.3, c.end) && d < best {
			best = d
			start = max(s.start, s.end-0.1)
		}
	}
	for _, s := range silences {
		if s.start > c.last+0.15 && s.start < c.end+0.15 {
			end = min(s.end, s.start+0.15)
			break
		}
	}
	c.start, c.end = max(0, start), end
	return c
}

// parseSpan lit un intervalle « DÉBUT-FIN » en secondes.
func parseSpan(s string) (span, error) {
	from, to, _ := strings.Cut(s, "-")
	start, err1 := strconv.ParseFloat(from, 64)
	end, err2 := strconv.ParseFloat(to, 64)
	if err1 != nil || err2 != nil || !(start >= 0 && end > start) || math.IsInf(end, 1) {
		return span{}, fmt.Errorf("intervalle invalide %q : attendu DÉBUT-FIN en secondes, par exemple 12.5-15", s)
	}
	return span{start, end}, nil
}

var notSlug = regexp.MustCompile(`[^\pL\pN]+`)

func slug(text string) string {
	r := []rune(strings.Trim(notSlug.ReplaceAllString(strings.ToLower(accents.Replace(text)), "-"), "-"))
	if len(r) > 60 {
		r = r[:60]
	}
	if len(r) == 0 {
		return "extrait"
	}
	return strings.TrimRight(string(r), "-")
}
