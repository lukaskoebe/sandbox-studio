package studiorepo

import (
	"bytes"
	"encoding/csv"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/lukaskoebe/sandbox-studio/internal/untrusted"
)

// The activity log (docs/design/studio-repository.md, phase 4): activity/<yyyy-mm>.csv, one row
// per decision on a request of the teammate's computers, which Studio commits once a day. The
// teammate can't change it (generated), and nothing in it is a secret: a cell that looks like
// one is redacted, as the push check would refuse it.

// ActivityColumns are the file's columns, its first line.
var ActivityColumns = []string{"time", "kind", "subject", "computer", "decision", "lifetime", "scope", "by", "note", "approval", "commit"}

// ActivityEntry is one row of the file.
type ActivityEntry struct {
	Time time.Time

	Kind, Subject, Computer, Decision, Lifetime, Scope, By, Note, Approval, Commit string
}

// MaxActivityFile is how large a month's file grows before the month goes on in another
// (activity/<yyyy-mm>-2.csv): well under the 5 MiB a file may have.
const MaxActivityFile = 4 << 20

// maxActivityCell is the most characters a cell keeps.
const maxActivityCell = 500

// ActivityPath is the file of the month t is in, in t's location; part 1 is the month's
// first file, part 2 its second.
func ActivityPath(t time.Time, part int) string {
	p := "activity/" + t.Format("2006-01")
	if part > 1 {
		p += "-" + strconv.Itoa(part)
	}
	return p + ".csv"
}

// AppendActivity is old, a month's file as main has it (nil: none yet, which starts with the
// columns), with rows added at its end.
func AppendActivity(old []byte, rows []ActivityEntry) []byte {
	var b bytes.Buffer
	b.Write(old)
	if len(old) > 0 && old[len(old)-1] != '\n' {
		b.WriteByte('\n')
	}
	w := csv.NewWriter(&b)
	if len(old) == 0 {
		_ = w.Write(ActivityColumns)
	}
	for _, r := range rows {
		_ = w.Write(r.cells())
	}
	w.Flush()
	return b.Bytes()
}

// AppendActivityRows is b with rows as ReadActivity reads them added, as they are.
func AppendActivityRows(b []byte, rows [][]string) []byte {
	var out bytes.Buffer
	out.Write(b)
	w := csv.NewWriter(&out)
	_ = w.WriteAll(rows)
	return out.Bytes()
}

// Key is what tells a row from another in the file: its time and approval. A row whose key a
// file has is in it already.
func (r ActivityEntry) Key() string {
	c := r.cells()
	return ActivityKey(c)
}

// ActivityKey is the key of a row as ReadActivity reads it (ActivityEntry.Key).
func ActivityKey(row []string) string {
	if len(row) < len(ActivityColumns) {
		return ""
	}
	return row[0] + "|" + row[9]
}

func (r ActivityEntry) cells() []string {
	return []string{
		r.Time.Format(time.RFC3339), cell(r.Kind), cell(r.Subject), cell(r.Computer), cell(r.Decision), cell(r.Lifetime),
		cell(r.Scope), cell(r.By), cell(r.Note), cell(r.Approval), cell(r.Commit),
	}
}

// cell is s as a cell: on one line, without what a reader can't see, at most maxActivityCell
// characters, credential-shaped text redacted, and safe to open in a spreadsheet: a cell that
// starts with =, +, -, @, a tab or a carriage return would be read as a formula there, so it
// starts with an apostrophe instead. encoding/csv quotes it as RFC 4180 says.
func cell(s string) string {
	s, _ = untrusted.Text(s)
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' || unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	for _, re := range secretLike {
		s = re.ReplaceAllString(s, "[redacted]")
	}
	if rs := []rune(s); len(rs) > maxActivityCell {
		s = string(rs[:maxActivityCell-1]) + "…"
	}
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		s = "'" + s
	}
	return s
}

// ReadActivity reads a month's file: its rows, without the columns' line. Rows that don't have
// every column are left out.
func ReadActivity(b []byte) [][]string {
	r := csv.NewReader(bytes.NewReader(b))
	r.FieldsPerRecord = -1
	all, _ := r.ReadAll()
	var out [][]string
	for i, row := range all {
		if i == 0 && len(row) > 0 && row[0] == ActivityColumns[0] {
			continue
		}
		if len(row) == len(ActivityColumns) {
			out = append(out, row)
		}
	}
	return out
}

const activityReadme = "## The columns\n\n" +
	"`time,kind,subject,computer,decision,lifetime,scope,by,note,approval,commit`\n\n" +
	"- **time**: when it was decided; **kind**: the request's kind, such as `network` or `mcp.call`; " +
	"**subject**: what was asked; **computer**: which of your computers asked.\n" +
	"- **decision**: `approved`, `denied` or `dismissed`, with `once` when it answered that one request.\n" +
	"- **lifetime**: how long the answer holds (`once`, a time such as `1h`, `session`, `always`); " +
	"**scope**: whom it covers (`sandbox`, `teammate`, `environment`).\n" +
	"- **by**: `user` or `device` (the user, on a paired device), `reviewer`, `open` or `curated` " +
	"(the security level), `studio` (a card replaced by a newer one, or withdrawn).\n" +
	"- **note**: the user's note; **approval**: the request's ID (`studio wait <id>`); " +
	"**commit**: the commit a lasting answer made, such as a rule in `network/rules.yaml`.\n\n" +
	"Studio adds the day's rows once a day. A cell that would start with `=`, `+`, `-` or `@` starts " +
	"with an apostrophe, so a spreadsheet doesn't take it for a formula. What waits for the user right " +
	"now is in `live/approvals/`, in your checkout only.\n"
