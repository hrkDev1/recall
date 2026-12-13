package main

import (
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"unicode"
)

func buildFallbackItems(rawQuery string) []SearchItem {
	trimmed := strings.TrimSpace(rawQuery)
	if trimmed == "" {
		return nil
	}

	var items []SearchItem

	if strings.HasPrefix(trimmed, ">") {
		inTerminal := strings.HasPrefix(trimmed, ">>")
		cmdText := strings.TrimSpace(strings.TrimLeft(trimmed, ">"))
		if cmdText != "" {
			sub := "Run shell command"
			if inTerminal {
				sub = "Run command in terminal"
			}
			items = append(items, SearchItem{
				Type:     "tool",
				Title:    "Run: " + cmdText,
				Sub:      sub,
				Exec:     cmdText,
				Terminal: inTerminal,
			})
		}
		return items
	}

	mathExpr := ""
	explicitMath := strings.HasPrefix(trimmed, "=")
	if explicitMath {
		mathExpr = strings.TrimSpace(strings.TrimPrefix(trimmed, "="))
	} else if looksLikeMathExpr(trimmed) {
		mathExpr = trimmed
	}
	if mathExpr != "" {
		if val, ok := evalMathExpr(mathExpr); ok {
			formatted := formatMathResult(val)
			copyCmd := fmt.Sprintf(
				"printf '%%s' %q | wl-copy 2>/dev/null || printf '%%s' %q | xclip -selection clipboard 2>/dev/null",
				formatted, formatted,
			)
			items = append(items, SearchItem{
				Type:  "tool",
				Title: "= " + formatted,
				Sub:   fmt.Sprintf("Copy result of %s to clipboard", mathExpr),
				Exec:  copyCmd,
			})
		}
	}

	if targetURL, ok := parseURLFallback(trimmed); ok {
		items = append(items, SearchItem{
			Type:  "tool",
			Title: "Open URL: " + targetURL,
			Sub:   targetURL,
			Exec:  fmt.Sprintf("xdg-open %q", targetURL),
		})
	}

	return items
}

func looksLikeMathExpr(s string) bool {
	hasOp := false
	hasDigit := false
	for _, r := range s {
		switch {
		case unicode.IsDigit(r):
			hasDigit = true
		case strings.ContainsRune("+-*/%^", r):
			hasOp = true
		case unicode.IsSpace(r) || r == '.' || r == '(' || r == ')':
		default:
			return false
		}
	}
	return hasDigit && hasOp
}

func formatMathResult(v float64) string {
	if math.Abs(v-math.Round(v)) < 1e-9 && math.Abs(v) < 1e15 {
		return strconv.FormatInt(int64(math.Round(v)), 10)
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func parseURLFallback(trimmed string) (string, bool) {
	if strings.ContainsAny(trimmed, " \t\n") {
		return "", false
	}
	if strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://") {
		u, err := url.ParseRequestURI(trimmed)
		if err == nil && u.Host != "" {
			return trimmed, true
		}
		return "", false
	}
	if strings.HasPrefix(trimmed, "localhost") && (len(trimmed) == len("localhost") || trimmed[len("localhost")] == ':' || trimmed[len("localhost")] == '/') {
		return "http://" + trimmed, true
	}

	hostPart := trimmed
	if idx := strings.IndexByte(hostPart, '/'); idx != -1 {
		hostPart = hostPart[:idx]
	}
	if idx := strings.IndexByte(hostPart, ':'); idx != -1 {
		hostPart = hostPart[:idx]
	}
	dot := strings.LastIndexByte(hostPart, '.')
	if dot <= 0 || dot >= len(hostPart)-1 {
		return "", false
	}
	tld := hostPart[dot+1:]
	if len(tld) < 2 {
		return "", false
	}
	for _, r := range tld {
		if !unicode.IsLetter(r) {
			return "", false
		}
	}
	return "https://" + trimmed, true
}

type mathParser struct {
	s   string
	pos int
}

func evalMathExpr(expr string) (float64, bool) {
	p := &mathParser{s: expr}
	val, ok := p.parseExpr()
	if !ok {
		return 0, false
	}
	p.skipSpace()
	if p.pos != len(p.s) || math.IsNaN(val) || math.IsInf(val, 0) {
		return 0, false
	}
	return val, true
}

func (p *mathParser) skipSpace() {
	for p.pos < len(p.s) && unicode.IsSpace(rune(p.s[p.pos])) {
		p.pos++
	}
}

func (p *mathParser) parseExpr() (float64, bool) {
	left, ok := p.parseTerm()
	if !ok {
		return 0, false
	}
	for {
		p.skipSpace()
		if p.pos >= len(p.s) {
			break
		}
		op := p.s[p.pos]
		if op != '+' && op != '-' {
			break
		}
		p.pos++
		right, ok := p.parseTerm()
		if !ok {
			return 0, false
		}
		if op == '+' {
			left += right
		} else {
			left -= right
		}
	}
	return left, true
}

func (p *mathParser) parseTerm() (float64, bool) {
	left, ok := p.parsePower()
	if !ok {
		return 0, false
	}
	for {
		p.skipSpace()
		if p.pos >= len(p.s) {
			break
		}
		op := p.s[p.pos]
		if op != '*' && op != '/' && op != '%' {
			break
		}
		p.pos++
		right, ok := p.parsePower()
		if !ok {
			return 0, false
		}
		switch op {
		case '*':
			left *= right
		case '/':
			if right == 0 {
				return 0, false
			}
			left /= right
		case '%':
			if right == 0 {
				return 0, false
			}
			left = math.Mod(left, right)
		}
	}
	return left, true
}

func (p *mathParser) parsePower() (float64, bool) {
	base, ok := p.parseUnary()
	if !ok {
		return 0, false
	}
	p.skipSpace()
	if p.pos < len(p.s) && p.s[p.pos] == '^' {
		p.pos++
		exp, ok := p.parsePower()
		if !ok {
			return 0, false
		}
		return math.Pow(base, exp), true
	}
	return base, true
}

func (p *mathParser) parseUnary() (float64, bool) {
	p.skipSpace()
	if p.pos < len(p.s) {
		switch p.s[p.pos] {
		case '+':
			p.pos++
			return p.parseUnary()
		case '-':
			p.pos++
			v, ok := p.parseUnary()
			return -v, ok
		}
	}
	return p.parsePrimary()
}

func (p *mathParser) parsePrimary() (float64, bool) {
	p.skipSpace()
	if p.pos >= len(p.s) {
		return 0, false
	}
	if p.s[p.pos] == '(' {
		p.pos++
		v, ok := p.parseExpr()
		if !ok {
			return 0, false
		}
		p.skipSpace()
		if p.pos >= len(p.s) || p.s[p.pos] != ')' {
			return 0, false
		}
		p.pos++
		return v, true
	}
	start := p.pos
	hasDot := false
	hasDigit := false
	for p.pos < len(p.s) {
		ch := p.s[p.pos]
		if ch >= '0' && ch <= '9' {
			hasDigit = true
			p.pos++
		} else if ch == '.' && !hasDot {
			hasDot = true
			p.pos++
		} else {
			break
		}
	}
	if !hasDigit {
		return 0, false
	}
	val, err := strconv.ParseFloat(p.s[start:p.pos], 64)
	if err != nil {
		return 0, false
	}
	return val, true
}
