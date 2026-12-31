package fetch

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/knoellp/owui-research/internal/core"
)

func TestClassify(t *testing.T) {
	const html = "<!DOCTYPE html><html><body><p>Hi</p></body></html>"
	png := "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"
	tests := []struct {
		name, contentType, file, body string
		want                          core.Format
		mismatch                      bool
	}{
		{"json", "application/json; charset=utf-8", "", `{"a":1}`, core.FormatJSON, false},
		{"json suffix", "application/vnd.api+json", "", `[1]`, core.FormatJSON, false},
		{"json scalar", "application/json", "", `"x"`, core.FormatJSON, false},
		{"json as html", "text/html", "", `{"a":1}`, core.FormatJSON, true},
		{"json as text", "text/plain", "", ` [1,2]`, core.FormatJSON, false},
		{"json without type", "", "", `{"a":1}`, core.FormatJSON, false},
		{"json with broken type", "application/json;;=", "", `{"a":1}`, core.FormatJSON, false},
		{"json after a no-break space", "application/json", "", "\u00a0{}", core.FormatText, true},
		{"broken json", "application/json", "", `{"a":1`, core.FormatText, true},
		{"html error as json", "application/json", "", html, core.FormatHTML, true},
		{"log line", "text/plain", "", "[INFO] started", core.FormatText, false},
		{"ndjson", "application/x-ndjson", "", "{\"a\":1}\n{\"a\":2}\n", core.FormatNDJSON, false},
		{"ndjson, one record", "application/x-ndjson", "", "{\"a\":1}\n", core.FormatNDJSON, false},
		{"ndjson undeclared", "", "", "{\"a\":1}\n\n{\"a\":2}", core.FormatNDJSON, false},

		{"xml", "text/xml", "", `<?xml version="1.0"?><r a="1"/>`, core.FormatXML, false},
		{"xml with doctype", "text/xml", "", `<?xml version="1.0"?><!DOCTYPE r SYSTEM "http://x/r.dtd"><r>1</r>`, core.FormatXML, false},
		{"xml with internal subset", "text/xml", "", `<!DOCTYPE r [<!ELEMENT r ANY>]><r>1</r>`, core.FormatXML, false},
		{"xml without type", "", "", `<feed xmlns="http://www.w3.org/2005/Atom"/>`, core.FormatXML, false},
		{"xml as html", "text/html", "", `<?xml version="1.0"?><rss version="2.0"/>`, core.FormatXML, true},
		{"xml with html-like root", "application/xml", "", `<table><r/></table>`, core.FormatXML, false},
		{"broken xml", "text/xml", "", `<r><a></r>`, core.FormatText, true},
		{"entity expansion", "text/xml", "", `<!DOCTYPE r [<!ENTITY a "aaaa">]><r>&a;</r>`, core.FormatText, true},
		{"deep xml", "text/xml", "", strings.Repeat("<a>", 5000) + strings.Repeat("</a>", 5000), core.FormatText, true},
		{"xhtml", "application/xhtml+xml", "", `<?xml version="1.0"?><html xmlns="http://www.w3.org/1999/xhtml"/>`, core.FormatHTML, false},
		{"xhtml as xml", "application/xml", "", `<?xml version="1.0"?><!-- c --><html/>`, core.FormatHTML, true},

		{"html", "text/html", "", html, core.FormatHTML, false},
		{"html fragment", "text/html", "", "Hello <b>you</b>", core.FormatHTML, false},
		{"html fragment with tag", "text/html", "", "<p>Hello", core.FormatHTML, false},
		{"html without type", "", "", "<div>Hello<br></div>", core.FormatHTML, false},
		{"html as text", "text/plain", "", html, core.FormatHTML, false},

		{"csv", "text/csv", "", "a,b\n1,2\n", core.FormatCSV, false},
		{"csv by name", "text/plain", "data.CSV", "a,b\n1,2\n", core.FormatCSV, false},
		{"tsv by name", "application/octet-stream", "x.tsv", "a\tb\n", core.FormatTSV, false},
		{"name loses against content", "text/plain", "x.csv", `{"a":1}`, core.FormatJSON, false},
		{"markdown", "text/markdown", "", "# Hi", core.FormatMarkdown, false},
		{"markdown with leading tag", "text/plain", "README.md", "<div align=\"center\"></div>\n\n# Hi", core.FormatMarkdown, false},
		{"markdown with leading link", "text/plain", "README.md", "[a](b)", core.FormatMarkdown, false},
		{"text", "text/plain", "", "hello", core.FormatText, false},
		{"text like a signature", "text/plain", "", "BMI is a number", core.FormatText, false},
		{"yaml", "application/yaml", "", "a: 1", core.FormatText, false},
		{"text as image", "image/png", "", "not found", core.FormatText, true},

		{"pdf", "application/pdf", "", "%PDF-1.7\n1 0 obj", core.FormatPDF, false},
		{"pdf as html", "text/html", "", "%PDF-1.7\n1 0 obj", core.FormatPDF, true},
		{"docx", "application/octet-stream", "", "PK\x03\x04\x14\x00\x06\x00[Content_Types].xml", core.FormatOffice, false},
		{"zip", "application/zip", "", "PK\x03\x04\x14\x00\x00\x00data.bin", core.FormatBinary, false},
		{"image", "image/png", "", png, core.FormatBinary, false},
		{"image as text", "text/csv", "", png, core.FormatBinary, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, body := classify([]byte(tt.body), tt.contentType, tt.file)
			if c.Format != tt.want || c.Mismatch != tt.mismatch {
				t.Errorf("got %+v, want %s, mismatch %v", c, tt.want, tt.mismatch)
			}
			if string(body) != tt.body {
				t.Errorf("body changed to %q", body)
			}
		})
	}
}

func TestCharsets(t *testing.T) {
	tests := []struct {
		name, contentType, body, want, charset string
		lossy                                  bool
	}{
		{"header", "text/plain; charset=ISO-8859-1", "Gr\xfc\xdfe", "Grüße", "windows-1252", false},
		{"header wins over meta", "text/html; charset=utf-8", `<meta charset="latin1">ü`, `<meta charset="latin1">ü`, "utf-8", false},
		{"utf-8 bom", "text/plain; charset=latin1", "\xef\xbb\xbfü", "ü", "utf-8", false},
		{"utf-16le bom", "text/plain", "\xff\xfeh\x00i\x00", "hi", "utf-16le", false},
		{"utf-16be bom", "", "\xfe\xff\x00h\x00i", "hi", "utf-16be", false},
		{"utf-16 header", "text/plain; charset=utf-16le", "h\x00i\x00", "hi", "utf-16le", false},
		{"xml declaration", "text/xml", "<?xml version=\"1.0\" encoding=\"ISO-8859-1\"?><r>\xfc</r>",
			`<?xml version="1.0" encoding="ISO-8859-1"?><r>ü</r>`, "windows-1252", false},
		{"html meta", "text/html", "<html><meta charset=\"iso-8859-2\">\xb1", `<html><meta charset="iso-8859-2">ą`, "iso-8859-2", false},
		{"shift_jis", "text/html; charset=Shift_JIS", "\x93\xfa\x96\x7b", "日本", "shift_jis", false},
		{"undeclared utf-8", "text/plain", "ü", "ü", "utf-8", false},
		{"undeclared legacy", "text/plain", "\xfc", "ü", "windows-1252", false},
		{"unknown label", "text/plain; charset=nonsense", "ü", "ü", "utf-8", false},
		{"json ignores the header", "application/json; charset=latin1", `"ü"`, `"ü"`, "utf-8", false},
		{"invalid utf-8", "text/plain; charset=utf-8", "a\xffb", "a\uFFFDb", "utf-8", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, body := classify([]byte(tt.body), tt.contentType, "")
			if string(body) != tt.want || c.Charset != tt.charset || c.Lossy != tt.lossy {
				t.Errorf("got %q %+v", body, c)
			}
		})
	}
}

func TestKinds(t *testing.T) {
	for f, want := range map[core.Format]core.Kind{
		core.FormatNDJSON: core.KindJSON, core.FormatXML: core.KindXML, core.FormatHTML: core.KindWeb, core.FormatTSV: core.KindCSV,
		core.FormatMarkdown: core.KindText, core.FormatPDF: core.KindDocument, core.FormatBinary: core.KindBinary,
	} {
		if f.Kind() != want {
			t.Errorf("%s: %s", f, f.Kind())
		}
	}
}

func FuzzClassify(f *testing.F) {
	f.Add([]byte(`{"a":1}`), "application/json", "")
	f.Add([]byte("<?xml version='1.0' encoding='utf-16'?><r/>"), "text/xml", "")
	f.Add([]byte("<!DOCTYPE x [ ]><x>"), "", "a.md")
	f.Add([]byte("\xff\xfe\x00"), "text/html; charset=big5", "x.csv")
	f.Fuzz(func(t *testing.T, body []byte, contentType, name string) {
		orig := bytes.Clone(body)
		c, out := classify(body, contentType, name)
		if !bytes.Equal(orig, body) {
			t.Fatal("the input was modified")
		}
		switch c.Format {
		case core.FormatPDF, core.FormatOffice, core.FormatBinary:
			if !bytes.Equal(out, orig) {
				t.Fatal("binary content was changed")
			}
			return
		case core.FormatJSON:
			if !json.Valid(out) {
				t.Fatal("invalid JSON reported as JSON")
			}
		case core.FormatNDJSON:
			for line := range bytes.Lines(out) {
				if line = bytes.Trim(line, " \t\r\n"); len(line) > 0 && !json.Valid(line) {
					t.Fatalf("invalid record %q", line)
				}
			}
		}
		if !utf8.Valid(out) {
			t.Fatalf("%s is not UTF-8", c.Format)
		}
	})
}
