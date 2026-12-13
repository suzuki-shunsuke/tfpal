package allowlist

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v4"
)

// Addition is a provider and its versions to add to tf-provider-allowlist.yaml.
type Addition struct {
	Provider string
	Versions []string
}

// IsAllowableVersion returns true if the version can be written in tf-provider-allowlist.yaml.
// Ranges and prerelease versions can't.
func IsAllowableVersion(version string) bool {
	return versionPattern.MatchString(version)
}

// sortAdditions sorts providers by the address and versions in ascending order.
func sortAdditions(additions []*Addition) []*Addition {
	sorted := make([]*Addition, 0, len(additions))
	for _, a := range additions {
		versions := slices.Clone(a.Versions)
		slices.SortFunc(versions, CompareVersions)
		sorted = append(sorted, &Addition{Provider: a.Provider, Versions: versions})
	}
	slices.SortFunc(sorted, func(a, b *Addition) int { return strings.Compare(a.Provider, b.Provider) })
	return sorted
}

// NewAllowlistFile renders a new tf-provider-allowlist.yaml with the platforms and the providers.
func NewAllowlistFile(platforms []string, additions []*Addition) string {
	var b strings.Builder
	b.WriteString("platforms:\n")
	for _, p := range platforms {
		b.WriteString("  - " + p + "\n")
	}
	sorted := sortAdditions(additions)
	if len(sorted) == 0 {
		b.WriteString("providers: []\n")
		return b.String()
	}
	b.WriteString("providers:\n")
	for _, a := range sorted {
		b.WriteString("  - provider: " + a.Provider + "\n")
		b.WriteString("    versions:\n")
		for _, v := range a.Versions {
			b.WriteString("      - " + quote(v) + "\n")
		}
	}
	return b.String()
}

// emptyFlowPattern matches an empty flow sequence at the start of a text.
var emptyFlowPattern = regexp.MustCompile(`^\[\s*\]`)

// insertion is lines inserted after a line of the original content.
type insertion struct {
	// after is the 0-based index of the line after which the lines are inserted.
	after int
	lines []string
	// order keeps the order of insertions after the same line.
	order int
}

// emptyFlow is an empty flow sequence `[]` replaced with a block sequence.
type emptyFlow struct {
	// line is the 0-based index of the line.
	line int
	// column is the 0-based rune index of `[`.
	column int
}

type editor struct {
	lines []string
	// crlf is true if the line ending of the content is CRLF.
	// Inserted lines end with the line ending of the content.
	crlf       bool
	insertions []*insertion
	emptyFlows []*emptyFlow
	// versionsItem is how items of versions are written in new block sequences.
	versionsItem *itemStyle
}

// itemStyle is how an item of versions is written.
type itemStyle struct {
	// depth is the number of columns from the key `versions` to `-`.
	depth int
	// dash is the text from `-` to the value, e.g. "- ".
	dash string
}

// defaultVersionsItem returns the style used if no existing provider can be followed.
func defaultVersionsItem() *itemStyle {
	return &itemStyle{depth: 2, dash: "- "} //nolint:mnd
}

// prefix returns the text before the value of an item of versions whose key is at the 0-based column.
func (s *itemStyle) prefix(keyColumn int) string {
	return strings.Repeat(" ", keyColumn+s.depth) + s.dash
}

// AddToAllowlist adds providers and versions to the content of tf-provider-allowlist.yaml without changing the existing lines.
// Versions are appended to the versions of the provider, and new providers are appended to providers.
// Empty flow sequences (`[]`) are replaced with block sequences.
// Adding to a non-empty flow sequence is an error.
// Inserted lines end with the line ending of the content, which is decided by the first line break.
// The content must be a valid tf-provider-allowlist.yaml. The result is validated.
func AddToAllowlist(content []byte, name string, additions []*Addition) (string, error) {
	file, err := ParseAllowlistFile(content, name)
	if err != nil {
		return "", err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(content, &doc); err != nil {
		return "", fmt.Errorf("parse %s: %w", name, err)
	}
	providersKey, providers, err := findProviders(&doc)
	if err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}
	e := &editor{lines: strings.Split(string(content), "\n"), crlf: isCRLF(content)}
	if err := e.add(file, providersKey, providers, additions); err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}
	result := e.apply()
	if _, err := ParseAllowlistFile([]byte(result), name); err != nil {
		return "", fmt.Errorf("the provider allowlist file after adding the versions is invalid: %w", err)
	}
	return result, nil
}

func (e *editor) add(file *File, providersKey, providers *yaml.Node, additions []*Addition) error {
	e.versionsItem = e.versionsItemStyle(providers)
	var newProviders []*Addition
	for _, a := range sortAdditions(additions) {
		versions := missingVersions(file, a)
		if len(versions) == 0 {
			continue
		}
		item := findProviderNode(providers, a.Provider)
		if item == nil {
			newProviders = append(newProviders, &Addition{Provider: a.Provider, Versions: versions})
			continue
		}
		if err := e.addVersions(item, versions); err != nil {
			return fmt.Errorf("add versions of %s: %w", a.Provider, err)
		}
	}
	if len(newProviders) == 0 {
		return nil
	}
	if err := e.addProviders(providersKey, providers, newProviders); err != nil {
		return fmt.Errorf("add providers: %w", err)
	}
	return nil
}

func missingVersions(file *File, a *Addition) []string {
	idx := slices.IndexFunc(file.Providers, func(p *AllowedProvider) bool { return p.Provider == a.Provider })
	var missing []string
	for _, v := range a.Versions {
		if idx >= 0 && slices.Contains(file.Providers[idx].Versions, v) {
			continue
		}
		missing = append(missing, v)
	}
	return missing
}

func mappingValue(m *yaml.Node, key string) (*yaml.Node, *yaml.Node) {
	if m.Kind != yaml.MappingNode {
		return nil, nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i], m.Content[i+1]
		}
	}
	return nil, nil
}

func findProviders(doc *yaml.Node) (*yaml.Node, *yaml.Node, error) {
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 {
		return nil, nil, errors.New("unexpected YAML document")
	}
	key, value := mappingValue(doc.Content[0], "providers")
	if key == nil || value.Kind != yaml.SequenceNode {
		return nil, nil, errors.New("providers must be a list")
	}
	return key, value, nil
}

func findProviderNode(providers *yaml.Node, provider string) *yaml.Node {
	for _, item := range providers.Content {
		if _, v := mappingValue(item, "provider"); v != nil && v.Value == provider {
			return item
		}
	}
	return nil
}

// lastLine returns the largest 1-based line of the node and its descendants.
func lastLine(n *yaml.Node) int {
	line := n.Line
	for _, c := range n.Content {
		line = max(line, lastLine(c))
	}
	return line
}

// indentOf returns the number of leading spaces of a line.
func indentOf(line string) int {
	return len(line) - len(strings.TrimLeft(line, " "))
}

// endOfItem returns the 0-based index of the last line of the last item of a block sequence,
// including the following comment lines indented at least as deep as the item.
func (e *editor) endOfItem(item *yaml.Node, itemIndent int) int {
	// A flow collection written over lines ends at its closing bracket,
	// which may be preceded by blank lines and comment lines and indented at any depth.
	end := max(lastLine(item)-1, e.flowEndLine(item))
	// Nodes have only the start positions, so the lines indented deeper than the item belong to the item.
	for end+1 < len(e.lines) {
		next := e.lines[end+1]
		if strings.TrimSpace(next) == "" || indentOf(next) <= itemIndent {
			break
		}
		end++
	}
	for end+1 < len(e.lines) {
		next := e.lines[end+1]
		trimmed := strings.TrimSpace(next)
		if !strings.HasPrefix(trimmed, "#") || indentOf(next) < itemIndent {
			break
		}
		end++
	}
	return end
}

// flowEndLine returns the largest 0-based index of the lines of the closing brackets
// of the flow collections in the node and its descendants, or -1 if there are none.
func (e *editor) flowEndLine(n *yaml.Node) int {
	if (n.Kind == yaml.SequenceNode || n.Kind == yaml.MappingNode) && n.Style&yaml.FlowStyle != 0 {
		// The descendants are inside the brackets.
		return e.closingBracketLine(n.Line-1, n.Column-1)
	}
	end := -1
	for _, c := range n.Content {
		end = max(end, e.flowEndLine(c))
	}
	return end
}

// flowScanner finds the closing bracket of a flow collection.
type flowScanner struct {
	depth int
	// quote is the quote character of the quoted scalar being scanned, or 0.
	quote rune
	// escaped is true if the previous character is a backslash in a double-quoted scalar.
	escaped bool
}

// scan scans a line from the column and returns true if the closing bracket is found.
// Comments are skipped, so a bracket in a comment isn't counted.
func (s *flowScanner) scan(runes []rune, column int) bool {
	for i := column; i < len(runes); i++ {
		if s.quote != 0 {
			s.scanQuoted(runes[i])
			continue
		}
		if isCommentStart(runes, i) {
			return false
		}
		if s.scanPlain(runes[i]) {
			return true
		}
	}
	return false
}

// isCommentStart returns true if a comment starts at the index of the line outside quoted scalars.
func isCommentStart(runes []rune, i int) bool {
	return runes[i] == '#' && (i == 0 || runes[i-1] == ' ' || runes[i-1] == '\t')
}

// scanPlain scans a character outside quoted scalars and comments,
// and returns true if it is the closing bracket.
func (s *flowScanner) scanPlain(c rune) bool {
	switch c {
	case '"', '\'':
		s.quote = c
	case '[', '{':
		s.depth++
	case ']', '}':
		s.depth--
		return s.depth == 0
	}
	return false
}

// scanQuoted scans a character in a quoted scalar.
// Two single quotes in a single-quoted scalar are an escaped quote,
// which is handled as the end and the start of quoted scalars.
func (s *flowScanner) scanQuoted(c rune) {
	switch {
	case s.escaped:
		s.escaped = false
	case s.quote == '"' && c == '\\':
		s.escaped = true
	case c == s.quote:
		s.quote = 0
	}
}

// closingBracketLine returns the 0-based index of the line of the bracket closing
// the flow collection which starts at the 0-based line and column.
// The column may point to a tag or an anchor before the opening bracket.
// If the closing bracket isn't found, it returns the line.
func (e *editor) closingBracketLine(line, column int) int {
	s := &flowScanner{}
	for i := line; i < len(e.lines); i++ {
		start := 0
		if i == line {
			start = column
		}
		if s.scan([]rune(e.lines[i]), start) {
			return i
		}
	}
	return line
}

// itemPrefix returns the text before the value of an item of a block sequence, e.g. "      - ".
func (e *editor) itemPrefix(item *yaml.Node) (string, error) {
	line := e.lines[item.Line-1]
	runes := []rune(line)
	if item.Column-1 > len(runes) {
		return "", errors.New("unexpected position of a list item")
	}
	prefix := string(runes[:item.Column-1])
	if strings.Trim(prefix, " -") != "" || !strings.Contains(prefix, "-") {
		return "", fmt.Errorf("unexpected list item at line %d. Write the list in the block style with one item per line", item.Line)
	}
	return prefix, nil
}

// versionsItemStyle returns how the first item of versions is written in the last provider
// whose versions is a non-empty block sequence.
// Providers whose first item of versions is written in an unexpected way are skipped.
// If no provider can be followed, it returns defaultVersionsItem().
func (e *editor) versionsItemStyle(providers *yaml.Node) *itemStyle {
	for _, item := range slices.Backward(providers.Content) {
		if item.Kind != yaml.MappingNode || item.Style&yaml.FlowStyle != 0 {
			continue
		}
		key, seq := mappingValue(item, "versions")
		if seq == nil || seq.Kind != yaml.SequenceNode || seq.Style&yaml.FlowStyle != 0 || len(seq.Content) == 0 {
			continue
		}
		if style := e.itemStyleOf(key, seq.Content[0]); style != nil {
			return style
		}
	}
	return defaultVersionsItem()
}

// itemStyleOf returns how an item of a block sequence is written relative to the key of the sequence,
// or nil if the item isn't written as spaces, `-`, spaces, and the value on one line.
func (e *editor) itemStyleOf(key, item *yaml.Node) *itemStyle {
	if item.Line < 1 || item.Line > len(e.lines) {
		return nil
	}
	prefix, err := e.itemPrefix(item)
	if err != nil {
		return nil
	}
	indent := indentOf(prefix)
	dash := prefix[indent:]
	depth := indent - (key.Column - 1)
	if depth < 0 || !strings.HasPrefix(dash, "-") || len(dash) < 2 || strings.Trim(dash[1:], " ") != "" {
		return nil
	}
	return &itemStyle{depth: depth, dash: dash}
}

func (e *editor) insert(after int, lines []string) {
	e.insertions = append(e.insertions, &insertion{after: after, lines: lines, order: len(e.insertions)})
}

// replaceEmptyFlow replaces an empty flow sequence with lines after the line of the key.
func (e *editor) replaceEmptyFlow(seq *yaml.Node, lines []string) error {
	runes := []rune(e.lines[seq.Line-1])
	if seq.Column-1 > len(runes) || !emptyFlowPattern.MatchString(string(runes[seq.Column-1:])) {
		return fmt.Errorf("write the empty list at line %d as [] on one line, or in the block style", seq.Line)
	}
	e.emptyFlows = append(e.emptyFlows, &emptyFlow{line: seq.Line - 1, column: seq.Column - 1})
	e.insert(seq.Line-1, lines)
	return nil
}

func (e *editor) addVersions(item *yaml.Node, versions []string) error {
	key, seq := mappingValue(item, "versions")
	if seq == nil || seq.Kind != yaml.SequenceNode {
		return errors.New("versions must be a list")
	}
	if seq.Style&yaml.FlowStyle != 0 {
		if len(seq.Content) > 0 {
			return errors.New("versions is written in the flow style ([...]). Rewrite it in the block style")
		}
		prefix := e.versionsItem.prefix(key.Column - 1)
		lines := make([]string, len(versions))
		for i, v := range versions {
			lines[i] = prefix + quote(v)
		}
		return e.replaceEmptyFlow(seq, lines)
	}
	last := seq.Content[len(seq.Content)-1]
	prefix, err := e.itemPrefix(last)
	if err != nil {
		return err
	}
	lines := make([]string, len(versions))
	for i, v := range versions {
		lines[i] = prefix + quote(v)
	}
	e.insert(e.endOfItem(last, indentOf(prefix)), lines)
	return nil
}

func providerLines(prefix string, versionsItem *itemStyle, a *Addition) []string {
	keyColumn := utf8.RuneCountInString(prefix)
	indent := strings.Repeat(" ", keyColumn)
	itemPrefix := versionsItem.prefix(keyColumn)
	lines := make([]string, 0, 2+len(a.Versions)) //nolint:mnd
	lines = append(lines, prefix+"provider: "+a.Provider, indent+"versions:")
	for _, v := range a.Versions {
		lines = append(lines, itemPrefix+quote(v))
	}
	return lines
}

func (e *editor) addProviders(key, seq *yaml.Node, additions []*Addition) error {
	if seq.Style&yaml.FlowStyle != 0 {
		if len(seq.Content) > 0 {
			return errors.New("providers is written in the flow style ([...]). Rewrite it in the block style")
		}
		prefix := strings.Repeat(" ", key.Column-1+2) + "- " //nolint:mnd
		var lines []string
		for _, a := range additions {
			lines = append(lines, providerLines(prefix, e.versionsItem, a)...)
		}
		return e.replaceEmptyFlow(seq, lines)
	}
	last := seq.Content[len(seq.Content)-1]
	if last.Kind != yaml.MappingNode || len(last.Content) == 0 || last.Style&yaml.FlowStyle != 0 {
		return fmt.Errorf("unexpected provider at line %d. Write it in the block style", last.Line)
	}
	// The column of a mapping item is the column of its first key.
	prefix, err := e.itemPrefix(last)
	if err != nil {
		return err
	}
	var lines []string
	for _, a := range additions {
		lines = append(lines, providerLines(prefix, e.versionsItem, a)...)
	}
	e.insert(e.endOfItem(last, indentOf(prefix)), lines)
	return nil
}

// isCRLF returns true if the first line break of the content is CRLF.
// Content without line breaks is treated as LF.
func isCRLF(content []byte) bool {
	i := bytes.IndexByte(content, '\n')
	return i > 0 && content[i-1] == '\r'
}

// apply applies the edits and returns the new content.
func (e *editor) apply() string {
	lines := slices.Clone(e.lines)
	for _, f := range e.emptyFlows {
		lines[f.line] = replaceEmptyFlowLine(lines[f.line], f.column)
	}
	last := len(lines) - 1
	// The last line has no line ending if the content doesn't end with a line break.
	insertedAfterLast := false
	// Apply from the bottom so that the indices of the lines above don't change.
	// Insertions after the same line keep their order.
	insertions := slices.Clone(e.insertions)
	slices.SortStableFunc(insertions, func(a, b *insertion) int {
		if a.after != b.after {
			return b.after - a.after
		}
		return b.order - a.order
	})
	for _, ins := range insertions {
		inserted := ins.lines
		if e.crlf {
			inserted = appendCR(ins.lines)
		}
		if ins.after == last {
			insertedAfterLast = true
		}
		lines = slices.Insert(lines, ins.after+1, inserted...)
	}
	if e.crlf && insertedAfterLast {
		// Lines are inserted after the last line, which has no line ending.
		// Put CRLF between the last line and the inserted lines, and keep the content without a line break at the end.
		lines[last] += "\r"
		lines[len(lines)-1] = strings.TrimSuffix(lines[len(lines)-1], "\r")
	}
	return strings.Join(lines, "\n")
}

// replaceEmptyFlowLine removes an empty flow sequence `[]` at the column from a line, keeping the comment after it and the line ending.
func replaceEmptyFlowLine(line string, column int) string {
	line, cr := strings.CutSuffix(line, "\r")
	runes := []rune(line)
	rest := emptyFlowPattern.ReplaceAllString(string(runes[column:]), "")
	head := strings.TrimRight(string(runes[:column]), " ")
	if rest = strings.TrimSpace(rest); rest != "" {
		// a comment after []
		head += " " + rest
	}
	if cr {
		head += "\r"
	}
	return head
}

// appendCR returns the lines with CR at the end, so that they end with CRLF when joined with LF.
func appendCR(lines []string) []string {
	ret := make([]string, len(lines))
	for i, l := range lines {
		ret[i] = l + "\r"
	}
	return ret
}
