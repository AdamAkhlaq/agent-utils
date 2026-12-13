# `toml2json`

Convert a TOML document to pretty-printed JSON.

## Usage

```sh
agent-utils toml2json [file]
```

Keys are emitted in sorted order, so the same input always gives byte-identical output. Integers and floats keep their types, and integers survive exactly up to the full signed 64-bit range. JSON has no infinity or NaN, so a float of `inf` or `nan` is an error (exit 1) that names its line and column, although it is valid TOML. TOML datetimes become JSON strings: offset date-times in RFC 3339 (a zero offset as `Z`), and local date-times, dates, and times in TOML's own form (`1979-05-27T07:32:00`, `1979-05-27`, `07:32:00`). A space between date and time becomes `T`, a time without seconds gains `:00`, and fractional seconds keep at most nine digits (nanoseconds); further digits are dropped. A UTF-8 byte order mark at the start of the input is skipped. Input must be UTF-8: an invalid byte is an error (exit 1) that names its line and column rather than being replaced with U+FFFD, and input that starts with a UTF-16 or UTF-32 byte order mark is reported as that encoding. Output pipes straight into `jq` or `json-fmt`. Invalid TOML is reported with its line and column, and so is nesting deeper than 10,000 levels: tables, dotted keys, arrays of tables, arrays, and inline tables all count, because each becomes a level of JSON. A dotted key or header with millions of parts fails with that error instead of crashing, though the parser still holds the whole line in memory first (about 100 bytes per input byte). Output is limited to 64 MiB or 64 times the input size, whichever is larger, because pretty-printing indents every line by its nesting depth: 20 KB nested 9,999 levels deep would print 200 MB. When the output would be larger, the command fails with exit 1 and an error that names the limit, before anything is written.

Bare keys allow only ASCII letters, digits, underscores, and hyphens. If a bare key starts with a non-ASCII character, the error names its Unicode code point. Quote the key to use it: `"à" = 1`.

## Examples

```sh
agent-utils toml2json Cargo.toml
cat pyproject.toml | agent-utils toml2json | jq -r .project.name
agent-utils toml2json config.toml | agent-utils json-fmt -c   # minified
```

---

[All commands](../../README.md#commands)
