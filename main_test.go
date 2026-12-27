package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/adamakhlaq/agent-utils/v2/internal/img"
)

// These tests pin the exit-code contract end to end through the real command
// registry: an agent branches on these codes alone, so a predicate's "no"
// must never share a code with a failure.
func TestExitCodes(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing")
	schema := filepath.Join(dir, "schema.json")
	badSchema := filepath.Join(dir, "bad-schema.json")
	remoteSchema := filepath.Join(dir, "remote-schema.json")
	for path, content := range map[string]string{
		schema:       `{"type": "object", "required": ["id"]}`,
		badSchema:    `{"type": "strin"}`,
		remoteSchema: `{"$ref": "https://example.com/schema.json"}`,
	} {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tinyPNG := encodePNG(t, 1, 2)
	oversizedPNG := encodePNG(t, 1, 1)
	binary.BigEndian.PutUint32(oversizedPNG[16:], 30000) // IHDR width
	binary.BigEndian.PutUint32(oversizedPNG[20:], 30000) // IHDR height
	binary.BigEndian.PutUint32(oversizedPNG[29:], crc32.ChecksumIEEE(oversizedPNG[12:29]))
	tallPNG := encodePNG(t, 1, 1)
	binary.BigEndian.PutUint32(tallPNG[16:], 1000)   // IHDR width
	binary.BigEndian.PutUint32(tallPNG[20:], 100000) // IHDR height
	binary.BigEndian.PutUint32(tallPNG[29:], crc32.ChecksumIEEE(tallPNG[12:29]))
	var blankPNG bytes.Buffer
	if err := png.Encode(&blankPNG, image.NewGray(image.Rect(0, 0, 64, 64))); err != nil {
		t.Fatal(err)
	}
	// 20 KB nested 9,999 deep, which would pretty-print to 200 MB.
	deepJSON := strings.Repeat("[", 9999) + strings.Repeat("]", 9999)
	// 60 KB of objects nested 10,000 deep, which would be 100 MB of YAML or TOML.
	deepObjects := strings.Repeat(`{"a":`, 10_000) + "1" + strings.Repeat("}", 10_000)
	// 300 KB of CSV, 100 header names of 1,000 bytes over 2,000 rows of empty
	// cells, which would be 203 MB of JSON.
	var wideCSV strings.Builder
	for i := range 100 {
		if i > 0 {
			wideCSV.WriteByte(',')
		}
		fmt.Fprintf(&wideCSV, "%01000d", i)
	}
	wideCSV.WriteString(strings.Repeat("\n"+strings.Repeat(",", 99), 2000))
	// 379 KB of objects that each have their own key, which would be 900 MB
	// of CSV.
	keys := make([]string, 30_000)
	for i := range keys {
		keys[i] = fmt.Sprintf(`{"k%d":1}`, i)
	}
	distinctKeys := "[" + strings.Join(keys, ",") + "]"
	// The billion laughs: 9 levels of 9 aliases, a 414-byte alias bomb.
	var laughs strings.Builder
	laughs.WriteString("a0: &a0 [lol,lol,lol,lol,lol,lol,lol,lol,lol]\n")
	for i := 1; i < 9; i++ {
		fmt.Fprintf(&laughs, "a%d: &a%d [%s]\n", i, i, strings.TrimSuffix(strings.Repeat(fmt.Sprintf("*a%d,", i-1), 9), ","))
	}
	tests := []struct {
		name  string
		args  []string
		stdin string
		want  int
	}{
		{name: "success", args: []string{"hex"}, stdin: "hi", want: 0},
		{name: "runtime failure", args: []string{"hex", "-d"}, stdin: "zz", want: 1},
		{name: "missing input file", args: []string{"hex", missing}, want: 1},
		{name: "qr image without a code is bad data", args: []string{"qr", "-d"}, stdin: blankPNG.String(), want: 1},
		{name: "usage error", args: []string{"hex", "-x"}, want: 2},
		{name: "unknown command", args: []string{"nonsense"}, want: 2},
		{name: "help", args: []string{"--help"}, want: 0},
		{name: "help help", args: []string{"help", "help"}, want: 0},
		{name: "help -h", args: []string{"help", "-h"}, want: 0},
		{name: "cidr contains true", args: []string{"cidr", "contains", "10.0.0.0/8", "10.1.2.3"}, want: 0},
		{name: "cidr contains false", args: []string{"cidr", "contains", "10.0.0.0/8", "192.168.0.1"}, want: 3},
		{name: "cidr overlaps false", args: []string{"cidr", "overlaps", "10.0.0.0/25", "10.0.0.128/25"}, want: 3},
		{name: "cidr malformed prefix is bad data", args: []string{"cidr", "info", "10.0.0.0/33"}, want: 1},
		{name: "cidr malformed address is bad data", args: []string{"cidr", "contains", "10.0.0.0/8", "10.0.0.256"}, want: 1},
		{name: "cidr split length out of range", args: []string{"cidr", "split", "10.0.0.0/24", "20"}, want: 2},
		{name: "cidr split too many subnets", args: []string{"cidr", "split", "10.0.0.0/8", "31"}, want: 2},
		{name: "cidr split malformed prefix", args: []string{"cidr", "split", "bad", "24"}, want: 1},
		{name: "color malformed value", args: []string{"color", "-to", "hex", "nonsense"}, want: 1},
		{name: "color bad flag value", args: []string{"color", "-to", "cmyk", "#fff"}, want: 2},
		{name: "cron valid expression", args: []string{"cron", "-from", "2026-01-01T00:00:00Z", "*/15 9-17 * * 1-5"}, want: 0},
		{name: "cron malformed expression", args: []string{"cron", "61 * * * *"}, want: 1},
		{name: "cron schedule that never runs", args: []string{"cron", "0 0 30 2 *"}, want: 1},
		{name: "cron empty stdin", args: []string{"cron"}, stdin: "", want: 1},
		{name: "cron unquoted expression", args: []string{"cron", "0", "9", "*", "*", "1"}, want: 2},
		{name: "cron count out of range", args: []string{"cron", "-n", "0", "* * * * *"}, want: 2},
		{name: "cron bad from timestamp", args: []string{"cron", "-from", "garbage", "* * * * *"}, want: 2},
		{name: "cron unknown zone", args: []string{"cron", "-z", "Mars/Olympus", "* * * * *"}, want: 2},
		{name: "semver compare malformed version", args: []string{"semver", "-compare", "1.2", "1.3"}, want: 1},
		{name: "time malformed timestamp", args: []string{"time", "garbage"}, want: 1},
		{name: "time add", args: []string{"time", "add", "2024-01-31", "P1M"}, want: 0},
		{name: "time add malformed timestamp", args: []string{"time", "add", "garbage", "P1D"}, want: 1},
		{name: "time add malformed duration", args: []string{"time", "add", "now", "3d"}, want: 1},
		{name: "time add out of range", args: []string{"time", "add", "now", "P300000000Y"}, want: 1},
		{name: "time add missing duration", args: []string{"time", "add", "now"}, want: 2},
		{name: "time add flag after mode", args: []string{"time", "add", "now", "P1D", "-json"}, want: 2},
		{name: "time add unknown zone", args: []string{"time", "-z", "Mars/Olympus", "add", "now", "P1D"}, want: 2},
		{name: "time diff", args: []string{"time", "diff", "2024-01-01", "now"}, want: 0},
		{name: "time diff malformed timestamp", args: []string{"time", "diff", "now", "garbage"}, want: 1},
		{name: "time diff with -f", args: []string{"time", "-f", "unix", "diff", "now", "now"}, want: 2},
		{name: "time unknown mode", args: []string{"time", "sub", "now", "P1D"}, want: 2},
		{name: "time flag after timestamp", args: []string{"time", "1755459000", "-z", "UTC"}, want: 2},
		{name: "time bad format beats bad timestamp", args: []string{"time", "-f", "bogus", "add", "garbage", "P1D"}, want: 2},
		{name: "time diff after --", args: []string{"time", "diff", "--", "-1", "1"}, want: 0},
		{name: "time add sub-nanosecond", args: []string{"time", "add", "now", "0.0000000005s"}, want: 1},
		{name: "urlparse malformed url", args: []string{"urlparse", "http://[::1"}, want: 1},
		{name: "calc success", args: []string{"calc", "-2^2"}, want: 0},
		{name: "calc syntax error", args: []string{"calc", "1 +"}, want: 1},
		{name: "calc division by zero", args: []string{"calc", "1/0"}, want: 1},
		{name: "calc empty expression", args: []string{"calc"}, stdin: "\n", want: 1},
		{name: "calc oversized result", args: []string{"calc", "10^10^10"}, want: 1},
		{name: "calc bad scale", args: []string{"calc", "-scale", "-1", "1/3"}, want: 2},
		{name: "calc unquoted expression", args: []string{"calc", "1", "+", "2"}, want: 2},
		{name: "quote shell", args: []string{"quote", "-as", "shell"}, stdin: "it's", want: 0},
		{name: "quote shell NUL is bad data", args: []string{"quote", "-as", "shell"}, stdin: "a\x00b", want: 1},
		{name: "quote json invalid UTF-8 is bad data", args: []string{"quote", "-as", "json"}, stdin: "a\xffb", want: 1},
		{name: "jwt-decode invalid UTF-8 payload is bad data", args: []string{"jwt-decode"}, stdin: "eyJhbGciOiJub25lIn0.eyJzdWIiOiJ4_3kifQ.sig", want: 1},
		{name: "quote decode malformed literal is bad data", args: []string{"quote", "-d", "-as", "json"}, stdin: `"abc`, want: 1},
		{name: "quote decode shell expansion is bad data", args: []string{"quote", "-d", "-as", "shell"}, stdin: "$HOME", want: 1},
		{name: "quote missing target", args: []string{"quote"}, stdin: "x", want: 2},
		{name: "quote unknown target", args: []string{"quote", "-as", "sql"}, stdin: "x", want: 2},
		{name: "quote decode regex", args: []string{"quote", "-d", "-as", "regex"}, stdin: "x", want: 2},
		{name: "semver check true", args: []string{"semver", "-check", ">=1.0.0", "1.2.3"}, want: 0},
		{name: "semver check false", args: []string{"semver", "-check", ">=2.0.0", "1.2.3"}, want: 3},
		{name: "semver check invalid version", args: []string{"semver", "-check", ">=1.0.0", "bad"}, want: 1},
		{name: "json-fmt check valid", args: []string{"json-fmt", "-check"}, stdin: `{"a": 1}`, want: 0},
		{name: "json-fmt check invalid", args: []string{"json-fmt", "-check"}, stdin: `{"a": }`, want: 3},
		{name: "json-fmt check missing file", args: []string{"json-fmt", "-check", missing}, want: 1},
		{name: "json-fmt pretty invalid", args: []string{"json-fmt"}, stdin: `{"a": }`, want: 1},
		{name: "json-fmt pretty output over the size limit", args: []string{"json-fmt"}, stdin: deepJSON, want: 1},
		{name: "json-fmt compact of deep input", args: []string{"json-fmt", "-c"}, stdin: deepJSON, want: 0},
		{name: "toml2json output over the size limit", args: []string{"toml2json"}, stdin: "a = " + deepJSON, want: 1},
		{name: "toml2json nesting past the depth limit", args: []string{"toml2json"}, stdin: strings.Repeat("a.", 1_000_000) + "a = 1", want: 1},
		{name: "toml2json infinity", args: []string{"toml2json"}, stdin: "a = inf", want: 1},
		{name: "xml2json output over the size limit", args: []string{"xml2json"}, stdin: strings.Repeat("<a><a/>", 4999) + "<a/>" + strings.Repeat("</a>", 4999), want: 1},
		{name: "xml2json nesting past the depth limit", args: []string{"xml2json"}, stdin: strings.Repeat("<a>", 1_000_000), want: 1},
		{name: "xml2json repeated siblings past the depth limit", args: []string{"xml2json"}, stdin: strings.Repeat("<a><a/>", 5001) + strings.Repeat("</a>", 5001), want: 1},
		{name: "yaml2json output over the size limit", args: []string{"yaml2json"}, stdin: deepJSON, want: 1},
		{name: "json-fmt check skips a leading byte order mark", args: []string{"json-fmt", "-check"}, stdin: "\xef\xbb\xbf{}", want: 0},
		{name: "json-fmt check invalid UTF-8 answers no", args: []string{"json-fmt", "-check"}, stdin: "{\"a\":\"x\xffy\"}", want: 3},
		{name: "json-fmt check UTF-16 answers no", args: []string{"json-fmt", "-check"}, stdin: "\xff\xfe{\x00}\x00", want: 3},
		{name: "json-fmt pretty invalid UTF-8 is bad data", args: []string{"json-fmt"}, stdin: "{\"a\":\"x\xffy\"}", want: 1},
		{name: "csv2json invalid UTF-8 is bad data", args: []string{"csv2json"}, stdin: "a,b\nx\xffy,2\n", want: 1},
		{name: "json2csv invalid UTF-8 is bad data", args: []string{"json2csv"}, stdin: "[{\"a\":\"x\xffy\"}]", want: 1},
		{name: "json2toml invalid UTF-8 is bad data", args: []string{"json2toml"}, stdin: "{\"a\":\"x\xffy\"}", want: 1},
		{name: "md-table invalid UTF-8 is bad data", args: []string{"md-table"}, stdin: "[{\"a\":\"x\xffy\"}]", want: 1},
		{name: "json2csv lone surrogate is bad data", args: []string{"json2csv"}, stdin: `[{"a":"\udc00"}]`, want: 1},
		{name: "json2toml lone surrogate is bad data", args: []string{"json2toml"}, stdin: `{"a":"\udc00"}`, want: 1},
		{name: "md-table lone surrogate is bad data", args: []string{"md-table"}, stdin: `[{"a":"\udc00"}]`, want: 1},
		{name: "json-schema lone surrogate is bad data", args: []string{"json-schema", schema}, stdin: `{"id": "\udc00"}`, want: 1},
		{name: "md-table csv invalid UTF-8 is bad data", args: []string{"md-table", "-csv"}, stdin: "a\nx\xffy\n", want: 1},
		{name: "md-table over the output limit is bad data", args: []string{"md-table"}, stdin: "[[" + strings.Repeat(`"",`, 7999) + `""]` + strings.Repeat(",[]", 8000) + "]", want: 1},
		{name: "yaml2json invalid UTF-8 is bad data", args: []string{"yaml2json"}, stdin: "a: x\xffy\n", want: 1},
		{name: "xml2json skips a leading byte order mark", args: []string{"xml2json"}, stdin: "\xef\xbb\xbf<a>1</a>", want: 0},
		{name: "toml2json skips a leading byte order mark", args: []string{"toml2json"}, stdin: "\xef\xbb\xbfa = 1", want: 0},
		{name: "byte order mark alone is empty input", args: []string{"csv2json"}, stdin: "\xef\xbb\xbf", want: 1},
		{name: "csv2json bare carriage return is bad data", args: []string{"csv2json"}, stdin: "a\r1\r", want: 1},
		{name: "csv2json output over the size limit", args: []string{"csv2json"}, stdin: wideCSV.String(), want: 1},
		{name: "json2csv output over the size limit", args: []string{"json2csv"}, stdin: distinctKeys, want: 1},
		{name: "csv2json quote separator is a usage error", args: []string{"csv2json", "-sep", `"`}, stdin: "a\n", want: 2},
		{name: "json2csv line feed separator is a usage error", args: []string{"json2csv", "-sep", "\n"}, stdin: `[{"a":1}]`, want: 2},
		{name: "hash verify match", args: []string{"hash", "-c", "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"}, stdin: "abc", want: 0},
		{name: "hash verify mismatch", args: []string{"hash", "-c", strings.Repeat("0", 64)}, stdin: "abc", want: 3},
		{name: "hash verify missing file", args: []string{"hash", "-c", strings.Repeat("0", 64), missing}, want: 1},
		{name: "yaml2json merge keys", args: []string{"yaml2json"}, stdin: "base: &b {a: 1}\nm: {<<: *b, c: 2}", want: 0},
		{name: "yaml2json alias bomb is bad data", args: []string{"yaml2json"}, stdin: laughs.String(), want: 1},
		{name: "yaml2json unknown alias is bad data", args: []string{"yaml2json"}, stdin: "a: *nope", want: 1},
		{name: "yaml2json invalid merge value is bad data", args: []string{"yaml2json"}, stdin: "m: {<<: 1}", want: 1},
		{name: "yaml2json infinity is bad data", args: []string{"yaml2json"}, stdin: "a: .inf", want: 1},
		{name: "yaml2json invalid tagged scalar is bad data", args: []string{"yaml2json"}, stdin: "a: !!int 1.5", want: 1},
		{name: "yaml2json nesting past the depth limit is bad data", args: []string{"yaml2json"}, stdin: strings.Repeat("[", 10_001) + strings.Repeat("]", 10_001), want: 1},
		{name: "yaml2json YAML 1.2 directive converts", args: []string{"yaml2json"}, stdin: "%YAML 1.2\n---\na: 1", want: 0},
		{name: "yaml2json TAG directive is unsupported input", args: []string{"yaml2json"}, stdin: "%TAG !e! tag:example.com,2000:\n---\na: !e!x 1", want: 1},
		{name: "yaml2json two tags on one node is bad data", args: []string{"yaml2json"}, stdin: "a: !!str !!str v", want: 1},
		{name: "json2yaml converts", args: []string{"json2yaml"}, stdin: `{"a":1e3,"b":"1e3"}`, want: 0},
		{name: "json2yaml duplicate key is bad data", args: []string{"json2yaml"}, stdin: `{"a":1,"a":2}`, want: 1},
		{name: "json2yaml lone surrogate is bad data", args: []string{"json2yaml"}, stdin: `{"a":"\ud800"}`, want: 1},
		{name: "json2yaml unknown flag is a usage error", args: []string{"json2yaml", "-x"}, stdin: `{}`, want: 2},
		{name: "json2yaml output over the size limit", args: []string{"json2yaml"}, stdin: deepObjects, want: 1},
		{name: "json2toml duplicate key is bad data", args: []string{"json2toml"}, stdin: `{"a":1,"a":2}`, want: 1},
		{name: "json2toml output over the size limit", args: []string{"json2toml"}, stdin: deepObjects, want: 1},
		{name: "yaml2json tag on an alias is bad data", args: []string{"yaml2json"}, stdin: "a: &x 5\nb: !!str *x", want: 1},
		{name: "json-schema valid", args: []string{"json-schema", schema}, stdin: `{"id": 1}`, want: 0},
		{name: "json-schema invalid", args: []string{"json-schema", schema}, stdin: `{}`, want: 3},
		{name: "json-schema malformed input", args: []string{"json-schema", schema}, stdin: `{"id": }`, want: 1},
		{name: "json-schema empty input", args: []string{"json-schema", schema}, stdin: "", want: 1},
		{name: "json-schema missing input file", args: []string{"json-schema", schema, missing}, want: 1},
		{name: "json-schema missing schema", args: []string{"json-schema", missing}, stdin: `{}`, want: 1},
		{name: "json-schema invalid schema", args: []string{"json-schema", badSchema}, stdin: `{}`, want: 1},
		{name: "json-schema remote ref", args: []string{"json-schema", remoteSchema}, stdin: `{}`, want: 1},
		{name: "json-schema no schema argument", args: []string{"json-schema"}, want: 2},
		{name: "json-schema too many arguments", args: []string{"json-schema", schema, missing, missing}, want: 2},
		{name: "png2jpeg image over the pixel limit is bad data", args: []string{"png2jpeg"}, stdin: string(oversizedPNG), want: 1},
		{name: "img-resize image over the pixel limit is bad data", args: []string{"img-resize", "-max", "100"}, stdin: string(oversizedPNG), want: 1},
		{name: "img-resize derived size over the pixel limit is bad data", args: []string{"img-resize", "-width", "12000"}, stdin: string(tinyPNG), want: 1},
		{name: "img-resize working area over the limit is bad data", args: []string{"img-resize", "-width", "2000", "-height", "1000"}, stdin: string(tallPNG), want: 1},
		{name: "img-resize requested size over the pixel limit", args: []string{"img-resize", "-width", "16000", "-height", "8001"}, stdin: string(tinyPNG), want: 2},
		{name: "qr -d image over the pixel limit is bad data", args: []string{"qr", "-d"}, stdin: string(oversizedPNG), want: 1},
		{name: "qr size over the pixel limit", args: []string{"qr", "-s", "11314", "hello"}, want: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout bytes.Buffer
			err := run(tt.args, strings.NewReader(tt.stdin), &stdout, io.Discard)
			if got := exitCode(err); got != tt.want {
				t.Errorf("exit code = %d (err = %v), want %d", got, err, tt.want)
			}
		})
	}
}

func TestRecoverPanic(t *testing.T) {
	err := recoverPanic(func() error { panic("boom") })
	if err == nil || !strings.Contains(err.Error(), "internal error") || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("recoverPanic() error = %v, want an internal error carrying the panic value", err)
	}
	if got := exitCode(err); got != 1 {
		t.Errorf("exit code = %d, want 1", got)
	}
	want := errors.New("plain")
	if got := recoverPanic(func() error { return want }); got != want {
		t.Errorf("recoverPanic() = %v, want the function's own error %v", got, want)
	}
}

// Every command must be documented well enough for an agent to use it from
// -h alone, and examples may only name commands that exist.
func TestRegistryDocumentation(t *testing.T) {
	commands := registry()
	for name, cmd := range commands {
		t.Run(name, func(t *testing.T) {
			if cmd.Summary == "" {
				t.Error("missing Summary")
			}
			if !strings.HasPrefix(cmd.Usage, "agent-utils "+name) {
				t.Errorf("Usage = %q, want it to start with %q", cmd.Usage, "agent-utils "+name)
			}
			if len(cmd.Examples) == 0 {
				t.Error("no Examples")
			}
			invokes := regexp.MustCompile(`agent-utils ` + regexp.QuoteMeta(name) + `(\s|$)`)
			for _, ex := range cmd.Examples {
				if !invokes.MatchString(ex.Command) {
					t.Errorf("example %q does not invoke agent-utils %s", ex.Command, name)
				}
			}
		})
	}
	for name := range examples {
		if _, ok := commands[name]; !ok {
			t.Errorf("examples has an entry for unknown command %q", name)
		}
	}
}

// The manifest asks every real command for -h with streams that fail if
// touched, so this also proves no command does work before parsing flags.
func TestCommandsManifest(t *testing.T) {
	var stdout bytes.Buffer
	if err := run([]string{"commands"}, strings.NewReader(""), &stdout, io.Discard); err != nil {
		t.Fatalf("commands error = %v", err)
	}
	var entries []struct {
		Name  string `json:"name"`
		Flags []struct {
			Name string `json:"name"`
		} `json:"flags"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &entries); err != nil {
		t.Fatalf("manifest is not valid JSON: %v", err)
	}
	if len(entries) != len(registry()) {
		t.Errorf("manifest lists %d commands, registry has %d", len(entries), len(registry()))
	}
	if !bytes.Contains(stdout.Bytes(), []byte("-to <snake|")) {
		t.Errorf("manifest does not write case's usage with < as is")
	}
	for _, e := range entries {
		if e.Name == "hash" && len(e.Flags) != 2 {
			t.Errorf("hash flags = %+v, want -a and -c", e.Flags)
		}
	}
}

// docs/commands holds the long-form reference for each command; this keeps it
// from drifting out of step with the binary as commands and flags change.
func TestCommandDocs(t *testing.T) {
	var stdout bytes.Buffer
	if err := run([]string{"commands"}, strings.NewReader(""), &stdout, io.Discard); err != nil {
		t.Fatalf("commands error = %v", err)
	}
	var entries []struct {
		Name  string   `json:"name"`
		Usage []string `json:"usage"`
		Flags []struct {
			Name string `json:"name"`
		} `json:"flags"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &entries); err != nil {
		t.Fatalf("manifest is not valid JSON: %v", err)
	}
	documented := map[string]bool{}
	for _, e := range entries {
		documented[e.Name] = true
		t.Run(e.Name, func(t *testing.T) {
			page, err := os.ReadFile(filepath.Join("docs", "commands", e.Name+".md"))
			if err != nil {
				t.Fatalf("missing docs page: %v", err)
			}
			for _, line := range e.Usage {
				if !strings.Contains(string(page), line) {
					t.Errorf("page does not show usage line %q", line)
				}
			}
			for _, f := range e.Flags {
				if !strings.Contains(string(page), "`"+f.Name+"`") && !strings.Contains(string(page), "`"+f.Name+" ") {
					t.Errorf("page does not document flag %s", f.Name)
				}
			}
		})
	}
	pages, err := filepath.Glob(filepath.Join("docs", "commands", "*.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range pages {
		if name := strings.TrimSuffix(filepath.Base(p), ".md"); !documented[name] {
			t.Errorf("%s documents %q, which is not a command", p, name)
		}
	}
}

func encodePNG(t *testing.T, width, height int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, width, height))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestExamples runs every example that states its output and needs no shell
// (no pipes, redirects, or variables), so the outputs shown by -h and the
// manifest cannot drift from what the binary prints.
func TestExamples(t *testing.T) {
	t.Chdir(t.TempDir())
	var qrPNG bytes.Buffer
	if err := img.QR(&qrPNG, "https://example.com", 256); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"qr.png", "photo.png"} {
		if err := os.WriteFile(name, qrPNG.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	quoted := regexp.MustCompile(`'[^']*'|"[^"]*"`)
	ran := 0
	for name, exs := range examples {
		for _, ex := range exs {
			if ex.Output == "" || strings.ContainsAny(quoted.ReplaceAllString(ex.Command, ""), "|<>$;&") {
				continue
			}
			ran++
			t.Run(name+"/"+ex.Command, func(t *testing.T) {
				words, err := shellWords(ex.Command)
				if err != nil {
					t.Fatal(err)
				}
				if len(words) == 0 || words[0] != "agent-utils" {
					t.Fatalf("example does not start with agent-utils: %q", ex.Command)
				}
				var stdout bytes.Buffer
				if err := run(words[1:], strings.NewReader(""), &stdout, io.Discard); err != nil {
					t.Fatalf("example failed: %v", err)
				}
				if got := strings.TrimSuffix(stdout.String(), "\n"); got != ex.Output {
					t.Errorf("example prints %q, its stated output is %q", got, ex.Output)
				}
			})
		}
	}
	if ran == 0 {
		t.Fatal("no example was runnable; the filter is broken")
	}
}

// shellWords splits a command line the way a POSIX shell would for the
// subset the examples use: whitespace-separated words, single quotes, and
// double quotes without escapes.
func shellWords(line string) ([]string, error) {
	var words []string
	var word strings.Builder
	inWord := false
	for i := 0; i < len(line); i++ {
		switch c := line[i]; {
		case c == '\'' || c == '"':
			end := strings.IndexByte(line[i+1:], c)
			if end == -1 {
				return nil, fmt.Errorf("unterminated %c quote in %q", c, line)
			}
			word.WriteString(line[i+1 : i+1+end])
			i += end + 1
			inWord = true
		case c == ' ' || c == '\t':
			if inWord {
				words = append(words, word.String())
				word.Reset()
				inWord = false
			}
		default:
			word.WriteByte(c)
			inWord = true
		}
	}
	if inWord {
		words = append(words, word.String())
	}
	return words, nil
}
