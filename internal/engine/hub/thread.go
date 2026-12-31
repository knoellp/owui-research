package hub

import (
	"fmt"
	"strings"
)

// post is a comment, a release or another text with an author.
type post struct {
	heading, author, date, body string
}

// change is a changed file.
type change struct {
	name, status, patch string
	added, deleted      int
}

// thread writes an issue, a pull request or a list of releases as Markdown.
func thread(title string, facts [][2]string, body, section string, posts []post) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", oneLine(title))
	for _, f := range facts {
		if f[1] != "" {
			fmt.Fprintf(&b, "- %s: %s\n", f[0], oneLine(f[1]))
		}
	}
	if body = strings.TrimSpace(body); body != "" {
		b.WriteString("\n" + body + "\n")
	}
	if len(posts) > 0 && section != "" {
		fmt.Fprintf(&b, "\n## %s\n", section)
	}
	for _, p := range posts {
		var by []string
		for _, s := range []string{p.heading, p.author, day(p.date)} {
			if s != "" {
				by = append(by, oneLine(s))
			}
		}
		fmt.Fprintf(&b, "\n### %s\n\n%s\n", strings.Join(by, ", "), strings.TrimSpace(p.body))
	}
	return b.String()
}

func changes(list []change) string {
	var b strings.Builder
	b.WriteString("\n## Changed files\n\n")
	for _, c := range list {
		fmt.Fprintf(&b, "- %s (%s, +%d -%d)\n", c.name, c.status, c.added, c.deleted)
	}
	for _, c := range list {
		if c.patch != "" {
			fmt.Fprintf(&b, "\n### %s\n\n%s\n", c.name, fence(c.patch))
		}
	}
	return b.String()
}

// fence puts a patch into a code block that the patch cannot close.
func fence(patch string) string {
	mark := "```"
	for strings.Contains(patch, mark) {
		mark += "`"
	}
	return mark + "diff\n" + strings.TrimRight(patch, "\n") + "\n" + mark
}

// ofTotal says that a list is incomplete.
func ofTotal(shown, total int) string {
	if shown < total {
		return fmt.Sprintf(" (the first %d of %d)", shown, total)
	}
	return ""
}
