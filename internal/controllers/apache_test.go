package controllers

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestApacheListingColumns(t *testing.T) {
	mod := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	files := s3objects{
		{"sub/", -1, time.Time{}},
		{"zero", 0, mod},
		{"a.txt", 2000, mod},
		{"b.bin", 2001, mod},
		{"c.iso", 2050000, mod},
		{"d.img", 5000000000, mod},
	}
	row := func(name, date, size string) string {
		return `<tr><td><a href="` + name + `">` + name +
			`</a></td><td>` + date + `</td><td>` + size +
			`</td></tr>`
	}
	day := "2026-01-02T03:04:05Z"
	want := `<!DOCTYPE html><html><head><meta name="viewport" ` +
		`content="width=device-width, initial-scale=1">` +
		`<title>Index of d/</title></head><body>` +
		`<h1>Index of d/</h1><pre><table><tr><th>Name</th>` +
		`<th>Last Modified</th><th>Size</th></tr>` +
		row("sub/", "-", "-") +
		row("zero", day, "0") +
		row("a.txt", day, "2000") +
		row("b.bin", day, "1k") +
		row("c.iso", day, "1M") +
		row("d.img", day, "4G") +
		`</table><hr></pre></body></html>`
	assert.Equal(t, want, toApache("d/", files))
}
