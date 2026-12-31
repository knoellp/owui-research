package web

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/knoellp/owui-research/internal/core"
)

const browserHint = "; a browser tool may be needed"

// Pages with more text than this are never rejected.
const (
	shortPage     = 1500
	veryShortPage = 400
	almostNoText  = 60
)

var (
	restrictedPhrases = regexp.MustCompile(`(?i)\b(access (to this page )?(has been |is )?denied|you have been blocked|request (was )?blocked|` +
		`verify(ing)? (that )?you are (a )?human|are you a (robot|human)|i'?m not a robot|unusual (traffic|activity)|` +
		`checking (if the site connection is secure|your browser)|just a moment|attention required|pardon our interruption|captcha|` +
		`zugriff verweigert|sind sie ein mensch|ich bin kein roboter)`)
	errorTitle = regexp.MustCompile(`(?i)\b(404|page not found|not found|page (does not|doesn'?t) exist|internal server error|` +
		`service unavailable|bad gateway|seite nicht gefunden|seite existiert nicht)\b`)
	needsScript     = regexp.MustCompile(`(?i)(enable|activate|requires?|need|aktivieren|benötigt)\b.{0,40}javascript|javascript.{0,40}(disabled|required|enabled|aktivier|deaktiviert)`)
	cookieWords     = regexp.MustCompile(`(?i)\b(cookies?|consent|einwilligung|tracking|privacy|datenschutz)\b`)
	challengeScript = regexp.MustCompile(`(?i)challenge|captcha`)
	appRoot         = regexp.MustCompile(`(?i)^(root|app|__next|__nuxt|svelte|application|main-app|react-root)$`)
)

// assess decides from several signals whether the page is what the user asked
// for. It returns nil for a usable page. Long pages always are.
func assess(doc *html.Node) *core.Error {
	var (
		text, noscript    strings.Builder
		headings, scripts int
		paragraphs        int
		password, root    bool
		challenge         bool
	)
	var visit func(*html.Node, bool)
	visit = func(n *html.Node, hidden bool) {
		hidden = hidden || invisible(n)
		switch n.DataAtom {
		case atom.Script:
			scripts++
			challenge = challenge || (n.FirstChild != nil && challengeScript.MatchString(n.FirstChild.Data))
		case atom.Noscript:
			walk(n, func(c *html.Node) bool {
				if c.Type == html.TextNode {
					noscript.WriteString(c.Data + " ")
				}
				return true
			})
		case atom.H1, atom.H2, atom.H3:
			if !hidden {
				headings++
			}
		case atom.P:
			if measure(n).plain > 80 {
				paragraphs++
			}
		case atom.Input:
			password = password || strings.EqualFold(attr(n, "type"), "password")
		}
		if n.Type == html.ElementNode && appRoot.MatchString(attr(n, "id")) && measure(n) == (size{}) {
			root = true
		}
		if n.Type == html.TextNode && !hidden {
			text.WriteString(n.Data + " ")
		}
		if n.DataAtom == atom.Noscript || n.DataAtom == atom.Svg || n.DataAtom == atom.Template {
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			visit(c, hidden)
		}
	}
	visit(doc, false)

	visible := oneLine(text.String())
	length := utf8.RuneCountInString(visible)
	title := titleOf(doc)
	problem := func(code core.Code, msg string) *core.Error { return &core.Error{Code: code, Message: msg} }

	if length > shortPage || paragraphs >= 3 {
		return nil
	}
	switch {
	case restrictedPhrases.MatchString(title) || (paragraphs == 0 && restrictedPhrases.MatchString(visible)):
		return problem(core.CodeAccessRestricted, "the site answered with an access check instead of the page"+browserHint)
	case challenge && length < almostNoText:
		return problem(core.CodeAccessRestricted, "the site answered with an access check instead of the page"+browserHint)
	case password && paragraphs == 0:
		return problem(core.CodeLoginRequired, "the site answered with a login page")
	case length < veryShortPage && errorTitle.MatchString(title):
		return problem(core.CodeEmptyContent, "the site answered with an error page instead of content")
	case length < veryShortPage && paragraphs == 0 && scripts > 0 &&
		(root || needsScript.MatchString(noscript.String()) || needsScript.MatchString(visible)):
		return problem(core.CodeJSRequired, "the page builds its content with JavaScript"+browserHint)
	case paragraphs <= 1 && headings <= 1 && len(cookieWords.FindAllString(visible, -1)) >= 4:
		return problem(core.CodeAccessRestricted, "the page only shows a cookie or consent dialog"+browserHint)
	case length < almostNoText && scripts > 0 && headings == 0:
		return problem(core.CodeJSRequired, "the page has almost no text without JavaScript"+browserHint)
	case length == 0:
		return problem(core.CodeEmptyContent, "the page has no text")
	}
	return nil
}
