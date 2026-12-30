package antigravity

import (
	"fmt"
	"strings"
)

// Antigravity tells of an edit as the text before and the text after. The
// interface shows a unified diff, as opencode gives it.

// mostLines is how long the two texts may be together to be compared line by
// line: beyond it all of the one is out and all of the other in.
const mostLines = 4000

const around = 3 // unchanged lines before and after a change

// change is one file of an edit, as opencode's edit tools name it.
type change struct {
	File      string `json:"file"`
	Patch     string `json:"patch"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
	Status    string `json:"status"`
}

type edited struct {
	op   byte // ' ', '-' or '+'
	text string
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(strings.ReplaceAll(s, "\r\n", "\n"), "\n"), "\n")
}

// compare finds the lines that are out and in, by their longest common sequence.
func compare(a, b []string) []edited {
	var out []edited
	for len(a) > 0 && len(b) > 0 && a[0] == b[0] {
		out = append(out, edited{' ', a[0]})
		a, b = a[1:], b[1:]
	}
	var tail []edited
	for len(a) > 0 && len(b) > 0 && a[len(a)-1] == b[len(b)-1] {
		tail = append(tail, edited{' ', a[len(a)-1]})
		a, b = a[:len(a)-1], b[:len(b)-1]
	}
	if len(a)+len(b) <= mostLines && len(a) > 0 && len(b) > 0 {
		// long[i][j] is the longest common sequence of a[i:] and b[j:].
		w := len(b) + 1
		long := make([]int32, (len(a)+1)*w)
		for i := len(a) - 1; i >= 0; i-- {
			for j := len(b) - 1; j >= 0; j-- {
				if a[i] == b[j] {
					long[i*w+j] = long[(i+1)*w+j+1] + 1
				} else {
					long[i*w+j] = max(long[(i+1)*w+j], long[i*w+j+1])
				}
			}
		}
		i, j := 0, 0
		for i < len(a) && j < len(b) {
			switch {
			case a[i] == b[j]:
				out = append(out, edited{' ', a[i]})
				i, j = i+1, j+1
			case long[(i+1)*w+j] >= long[i*w+j+1]:
				out = append(out, edited{'-', a[i]})
				i++
			default:
				out = append(out, edited{'+', b[j]})
				j++
			}
		}
		a, b = a[i:], b[j:]
	}
	for _, l := range a {
		out = append(out, edited{'-', l})
	}
	for _, l := range b {
		out = append(out, edited{'+', l})
	}
	for i := len(tail) - 1; i >= 0; i-- {
		out = append(out, tail[i])
	}
	return out
}

// diff is the change from before to after, whose first line is line first of
// the file.
func diff(file, before, after string, first int, isNew bool) change {
	c := change{File: file, Status: "modified"}
	if isNew {
		c.Status = "added"
	}
	all := compare(splitLines(before), splitLines(after))
	var b strings.Builder
	fmt.Fprintf(&b, "--- %s\n+++ %s\n", file, file)
	oldNo, newNo := first, first
	for i := 0; i < len(all); {
		if all[i].op == ' ' {
			i, oldNo, newNo = i+1, oldNo+1, newNo+1
			continue
		}
		// From a change to the last one that is near it.
		end, still := i, 0
		for j := i; j < len(all) && still <= 2*around; j++ {
			if all[j].op == ' ' {
				still++
			} else {
				end, still = j+1, 0
			}
		}
		from, to := max(i-around, 0), min(end+around, len(all))
		oldAt, newAt := oldNo-(i-from), newNo-(i-from)
		var body strings.Builder
		olds, news := 0, 0
		for _, l := range all[from:to] {
			body.WriteByte(l.op)
			body.WriteString(l.text)
			body.WriteByte('\n')
			if l.op != '+' {
				olds++
			}
			if l.op != '-' {
				news++
			}
			switch l.op {
			case '+':
				c.Additions++
			case '-':
				c.Deletions++
			}
		}
		if olds == 0 {
			oldAt = max(oldAt-1, 0)
		}
		if news == 0 {
			newAt = max(newAt-1, 0)
		}
		fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n%s", oldAt, olds, newAt, news, body.String())
		oldNo, newNo = oldNo-(i-from)+olds, newNo-(i-from)+news
		i = to
	}
	c.Patch = b.String()
	return c
}
