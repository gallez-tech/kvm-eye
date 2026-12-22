package ocr

import (
	"bufio"
	"bytes"
	"errors"
	"image"
	"math"
	"strconv"
	"strings"

	"github.com/gallez-tech/kvm-eye/internal/display"
)

type Span struct {
	Text string `json:"text"`
	display.Region
	Confidence float64 `json:"confidence"`
}

type Document struct {
	Text  string `json:"text"`
	Words []Span `json:"words"`
}

func parse(data []byte, rect image.Rectangle) (Document, error) {
	bad := errors.New("invalid Tesseract TSV output")
	s := bufio.NewScanner(bytes.NewReader(data))
	if !s.Scan() || !strings.HasPrefix(s.Text(), "level\tpage_num\t") {
		return Document{}, bad
	}
	d := Document{Words: []Span{}}
	var text strings.Builder
	var prev string
	for s.Scan() {
		row := strings.SplitN(s.Text(), "\t", 12)
		if len(row) != 12 {
			return Document{}, bad
		}
		word := strings.TrimSpace(row[11])
		if row[0] != "5" || word == "" {
			continue
		}
		var xywh [4]int
		for i := range xywh {
			n, err := strconv.Atoi(row[i+6])
			if err != nil || n < 0 || n > 65535 {
				return Document{}, bad
			}
			xywh[i] = n
		}
		conf, err := strconv.ParseFloat(row[10], 64)
		if err != nil || math.IsNaN(conf) || conf < 0 || conf > 100 || xywh[0]+xywh[2] > rect.Dx() || xywh[1]+xywh[3] > rect.Dy() {
			return Document{}, bad
		}
		if xywh[2] == 0 || xywh[3] == 0 {
			continue
		}
		line := strings.Join(row[1:5], "/")
		if text.Len() > 0 {
			if prev == line {
				text.WriteByte(' ')
			} else {
				text.WriteByte('\n')
			}
		}
		prev = line
		text.WriteString(word)
		r := display.Region{X: rect.Min.X + xywh[0], Y: rect.Min.Y + xywh[1], Width: xywh[2], Height: xywh[3]}
		d.Words = append(d.Words, Span{Text: word, Region: r, Confidence: conf})
	}
	if s.Err() != nil {
		return Document{}, bad
	}
	d.Text = text.String()
	return d, nil
}

// Find matches literal text ignoring case and whitespace differences. A
// partial word match includes the whole word in its returned bounding box.
func (d Document) Find(query string) []Span {
	query = strings.ToLower(strings.Join(strings.Fields(query), " "))
	matches := []Span{}
	if query == "" {
		return matches
	}
	var text strings.Builder
	starts := make([]int, len(d.Words))
	for i, w := range d.Words {
		if i > 0 {
			text.WriteByte(' ')
		}
		starts[i] = text.Len()
		text.WriteString(strings.ToLower(w.Text))
	}
	haystack := text.String()
	for start, i := 0, 0; start < len(haystack); {
		idx := strings.Index(haystack[start:], query)
		if idx < 0 {
			break
		}
		idx += start
		for i+1 < len(starts) && starts[i+1] <= idx {
			i++
		}
		var box image.Rectangle
		var conf float64
		var words []string
		for i < len(starts) && starts[i] < idx+len(query) {
			w := d.Words[i]
			box = box.Union(image.Rect(w.X, w.Y, w.X+w.Width, w.Y+w.Height))
			conf += w.Confidence
			words = append(words, w.Text)
			i++
		}
		matches = append(matches, Span{Text: strings.Join(words, " "), Region: display.Region{X: box.Min.X, Y: box.Min.Y, Width: box.Dx(), Height: box.Dy()}, Confidence: conf / float64(len(words))})
		if i == len(starts) {
			break
		}
		start = starts[i]
	}
	return matches
}
