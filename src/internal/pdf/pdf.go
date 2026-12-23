package pdf

import (
	"bytes"
	"fmt"
	"os"
	"strings"

	"github.com/go-pdf/fpdf"
)

func findFont(candidates ...string) string {
	for _, p := range candidates {
		if p == "" {
			continue
		}
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

func Render(title, summary, regular, bold string) ([]byte, error) {
	reg := findFont(regular,
		"/usr/share/fonts/dejavu/DejaVuSans.ttf",
		"/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf")
	if reg == "" {
		return nil, fmt.Errorf("не найден шрифт DejaVuSans")
	}
	b := findFont(bold,
		"/usr/share/fonts/dejavu/DejaVuSans-Bold.ttf",
		"/usr/share/fonts/truetype/dejavu/DejaVuSans-Bold.ttf")
	if b == "" {
		b = reg
	}
	p := fpdf.New("P", "mm", "A4", "")
	p.AddUTF8Font("DejaVu", "", reg)
	p.AddUTF8Font("DejaVu", "B", b)
	p.SetMargins(15, 15, 15)
	p.SetAutoPageBreak(true, 15)
	p.AddPage()
	p.SetFont("DejaVu", "B", 16)
	p.MultiCell(0, 8, title, "", "L", false)
	p.Ln(4)
	p.SetFont("DejaVu", "", 11)
	for _, para := range strings.Split(summary, "\n\n") {
		para = strings.TrimSpace(para)
		if para == "" {
			continue
		}
		p.MultiCell(0, 6, para, "", "L", false)
		p.Ln(2)
	}
	var buf bytes.Buffer
	if err := p.Output(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}