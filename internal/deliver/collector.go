// Package deliver puts generated config into files that the user already has.
package deliver

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Processors are processors for an OpenTelemetry Collector.
type Processors struct {
	Names []string // in the order in which the pipeline must run them
	YAML  string   // their settings, one "name:" after the other, not indented
}

// Build makes the processors. It gets the settings of all processors that the
// config has now, so that it can keep what an earlier run added.
type Build func(existing map[string]any) (Processors, error)

// AddProcessors adds processors to the collector config in a YAML file, and to
// its metrics pipelines, before batch. Only pipelines that scrape are changed.
// Processors with a name in own are replaced: they are from an earlier run.
//
// The config can be the whole file or a part of it: the config section of an
// OpenTelemetryCollector or of Helm values, or text in a ConfigMap. places says
// which pipelines are in the result.
//
// The file is changed as text, line by line. Reading it and writing it again
// with a YAML library would be easier, but would change the user's formatting
// everywhere, and the real change would be hard to see in Git.
func AddProcessors(file []byte, own []string, build Build) (result []byte, places []string, err error) {
	text := string(file)
	windows := strings.Contains(text, "\r\n")
	text = strings.ReplaceAll(text, "\r\n", "\n")

	e := &editor{own: own, build: build}
	changed, err := e.edit(text, "")
	if err != nil {
		return nil, nil, err
	}
	if len(e.places) == 0 {
		if e.configs > 0 {
			return nil, nil, errors.New("no metrics pipeline here has a prometheus receiver. The processors belong in the collector that scrapes the metrics")
		}
		return nil, nil, errors.New("no collector config with service.pipelines found. With Helm, the pipeline may only be in the chart's defaults: copy it into your values first")
	}
	if err := e.onlyOwnChanges(text, changed); err != nil {
		return nil, nil, err
	}
	if windows {
		changed = strings.ReplaceAll(changed, "\n", "\r\n")
	}
	return []byte(changed), e.places, nil
}

type editor struct {
	own     []string
	build   Build
	configs int // collector configs seen, also those that don't scrape
	places  []string
}

// found is a collector config: a part of the file, or YAML inside a text.
type found struct {
	path string
	node *yaml.Node
}

// edit changes all collector configs in text. Every change moves the lines
// below it, so the text is parsed again after each one.
func (e *editor) edit(text, path string) (string, error) {
	docs, err := parse(text)
	if err != nil {
		return "", fmt.Errorf("not valid YAML (a Helm template can't be changed, only its values): %w", err)
	}
	for i := range find(docs) {
		docs, err := parse(text)
		if err != nil {
			return "", err
		}
		f := find(docs)[i]
		where := strings.Trim(path+"."+f.path, ".")
		if f.node.Kind == yaml.ScalarNode {
			text, err = e.editInside(text, f.node, where)
		} else {
			e.configs++
			text, err = e.editConfig(text, i, where)
		}
		if err != nil {
			return "", err
		}
	}
	return text, nil
}

// editInside changes a config that is written as text, after "config: |".
func (e *editor) editInside(text string, node *yaml.Node, path string) (string, error) {
	value := strings.TrimRight(node.Value, "\n")
	changed, err := e.edit(value+"\n", path)
	if err != nil {
		return "", err
	}
	lines := strings.Split(text, "\n")
	old := strings.Split(value, "\n")
	first := node.Line // the line after the "|"; Line counts from 1
	for first < len(lines) && strings.TrimSpace(lines[first]) == "" && old[0] != "" {
		first++
	}
	indent := ""
	for i, line := range old {
		if line == "" {
			continue
		}
		var ok bool
		if first+i < len(lines) {
			indent, ok = strings.CutSuffix(lines[first+i], line)
		}
		if !ok || strings.TrimSpace(indent) != "" {
			return "", fmt.Errorf("%s: can't find the lines of this text", path)
		}
		break
	}
	replacement := strings.Split(strings.TrimRight(changed, "\n"), "\n")
	return strings.Join(slices.Replace(lines, first, first+len(old), indentLines(replacement, indent)...), "\n"), nil
}

// editConfig changes the config with number i of the text.
func (e *editor) editConfig(text string, i int, path string) (string, error) {
	// config finds the config again after a change.
	config := func() *yaml.Node {
		docs, err := parse(text)
		if err != nil {
			return &yaml.Node{} // the caller compares old and new at the end
		}
		if all := find(docs); i < len(all) {
			return all[i].node
		}
		return &yaml.Node{}
	}
	pipelines := scraping(config())
	if len(pipelines) == 0 {
		return text, nil
	}

	existing := map[string]any{}
	if node := get(config(), "processors"); node != nil {
		if err := node.Decode(&existing); err != nil {
			return "", fmt.Errorf("%s: processors: %w", path, err)
		}
	}
	add, err := e.build(existing)
	if err != nil {
		return "", err
	}

	for _, name := range pipelines {
		where := strings.Trim(path+".service.pipelines."+name, ".")
		list := func() *yaml.Node { return get(config(), "service", "pipelines", name, "processors") }
		if err := checkList(list()); err != nil {
			return "", fmt.Errorf("%s: %w", where, err)
		}
		if !e.inOrder(list(), add.Names) {
			// First insert, then remove the old ones: a list that is empty in
			// between would no longer be a list.
			at := insertAt(list())
			text = insertItems(text, list(), at, add.Names)
			for j := 0; j < len(list().Content); {
				isNew := j >= at && j < at+len(add.Names)
				if isNew || !slices.Contains(e.own, list().Content[j].Value) {
					j++
					continue
				}
				text = removeItem(text, list(), j)
				if j < at {
					at--
				}
			}
		}
		if l := list(); l == nil || !e.inOrder(l, add.Names) {
			return "", fmt.Errorf("%s: can't change this list of processors", where)
		}
		e.places = append(e.places, where)
	}

	for _, name := range e.own {
		if key := keyNode(get(config(), "processors"), name); key != nil {
			text = removeBlock(text, key)
		}
	}
	text, err = insertProcessors(text, config(), add.YAML)
	if err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	for _, name := range add.Names {
		if get(config(), "processors", name) == nil {
			return "", fmt.Errorf("%s: can't add to these processors", path)
		}
	}
	return text, nil
}

func checkList(list *yaml.Node) error {
	switch {
	case list == nil || list.Kind == yaml.ScalarNode:
		// In Helm values, a missing list means the list of the chart. Adding
		// one here would replace it, and nobody would notice.
		return errors.New("the pipeline has no list of processors. Add one first, such as [memory_limiter, batch]")
	case list.Kind != yaml.SequenceNode || list.Anchor != "":
		return errors.New("the list of processors is shared with another place (& or *). Write it out first")
	}
	return nil
}

// inOrder says whether the list has exactly these of our processors, next to
// each other. Then it stays as it is, also if the user moved them.
func (e *editor) inOrder(list *yaml.Node, names []string) bool {
	var values, ours []string
	for _, item := range list.Content {
		values = append(values, item.Value)
		if slices.Contains(e.own, item.Value) {
			ours = append(ours, item.Value)
		}
	}
	start := slices.Index(values, names[0])
	return slices.Equal(ours, names) && slices.Equal(values[start:start+len(names)], names)
}

// removeItem removes an item from a list, which is [a, b] or has a line per item.
func removeItem(text string, list *yaml.Node, i int) string {
	lines := strings.Split(text, "\n")
	item := list.Content[i]
	if list.Style&yaml.FlowStyle == 0 {
		return strings.Join(slices.Delete(lines, item.Line-1, item.Line), "\n")
	}
	// Remove up to the next item, or from the end of the one before. If they
	// are on different lines, only the item and its comma go.
	line := []rune(lines[item.Line-1])
	from, to := item.Column-1, item.Column-1+len([]rune(item.Value))
	if item.Style&(yaml.DoubleQuotedStyle|yaml.SingleQuotedStyle) != 0 {
		to += 2
	}
	switch {
	case i+1 < len(list.Content) && list.Content[i+1].Line == item.Line:
		to = list.Content[i+1].Column - 1
	case i+1 < len(list.Content):
		if rest := string(line[to:]); strings.HasPrefix(strings.TrimSpace(rest), ",") {
			to += len([]rune(rest[:strings.Index(rest, ",")+1]))
		}
	case i > 0 && list.Content[i-1].Line == item.Line:
		before := string(line[:from])
		from = len([]rune(before[:strings.LastIndex(before, ",")]))
	}
	lines[item.Line-1] = string(line[:from]) + string(line[to:])
	return strings.Join(lines, "\n")
}

// insertAt returns the place for our processors: before batch, or at the end if
// there is no batch. There, the metrics have the names that Mimir will see.
func insertAt(list *yaml.Node) int {
	if i := slices.IndexFunc(list.Content, func(n *yaml.Node) bool { return kind(n.Value) == "batch" }); i >= 0 {
		return i
	}
	return len(list.Content)
}

// insertItems inserts names before the item with number at.
func insertItems(text string, list *yaml.Node, at int, names []string) string {
	lines := strings.Split(text, "\n")

	if list.Style&yaml.FlowStyle != 0 {
		insert := strings.Join(names, ", ")
		row, column := list.Line-1, list.Column // after the "["
		switch {
		case at < len(list.Content):
			row, column = list.Content[at].Line-1, list.Content[at].Column-1
			insert += ", "
		case len(list.Content) > 0:
			last := list.Content[len(list.Content)-1]
			row, column = last.Line-1, last.Column-1+len([]rune(last.Value))
			if last.Style&(yaml.DoubleQuotedStyle|yaml.SingleQuotedStyle) != 0 {
				column += 2
			}
			insert = ", " + insert
		}
		line := []rune(lines[row])
		lines[row] = string(line[:column]) + insert + string(line[column:])
		return strings.Join(lines, "\n")
	}

	// A list with a line per item has at least one item.
	row := list.Content[len(list.Content)-1].Line // the line below the last item
	if at < len(list.Content) {
		row = list.Content[at].Line - 1
		for row > 0 && strings.HasPrefix(strings.TrimSpace(lines[row-1]), "#") {
			row-- // a comment above batch stays with batch
		}
	}
	indent, _, _ := strings.Cut(lines[list.Content[0].Line-1], "-")
	items := make([]string, len(names))
	for i, name := range names {
		items[i] = indent + "- " + name
	}
	return strings.Join(slices.Insert(lines, row, items...), "\n")
}

// headerMark starts the comment above our processors. It goes with them.
const headerMark = "# Made by seriesprune"

// removeBlock removes a key with everything that is indented below it.
func removeBlock(text string, key *yaml.Node) string {
	lines := strings.Split(text, "\n")
	from, to := key.Line-1, key.Line
	for i := to; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "" {
			continue // only part of the block if more of it follows
		}
		if indentOf(lines[i]) < key.Column {
			break
		}
		to = i + 1
	}
	if from > 0 && strings.HasPrefix(strings.TrimSpace(lines[from-1]), headerMark) {
		from--
	}
	return strings.Join(slices.Delete(lines, from, to), "\n")
}

// insertProcessors inserts settings at the top of the processors.
func insertProcessors(text string, config *yaml.Node, settings string) (string, error) {
	lines := strings.Split(text, "\n")
	block := strings.Split(strings.TrimRight(settings, "\n"), "\n")

	key := keyNode(config, "processors")
	if key == nil {
		service := keyNode(config, "service")
		indent := strings.Repeat(" ", service.Column-1)
		block = append([]string{indent + "processors:"}, indentLines(block, indent+"  ")...)
		return strings.Join(slices.Insert(lines, service.Line-1, block...), "\n"), nil
	}

	value := get(config, "processors")
	indent := strings.Repeat(" ", key.Column+1)
	switch {
	case value.Kind == yaml.MappingNode && len(value.Content) > 0:
		if value.Style&yaml.FlowStyle != 0 {
			return "", errors.New("processors is written in one line, as {...}. Write it out first")
		}
		indent = strings.Repeat(" ", value.Content[0].Column-1)
	case value.Kind == yaml.MappingNode && value.Style&yaml.FlowStyle != 0: // {}
		lines[key.Line-1] = strings.Replace(lines[key.Line-1], "{}", "", 1)
		lines[key.Line-1] = strings.TrimRight(lines[key.Line-1], " ")
	case value.Kind != yaml.MappingNode && value.Tag != "!!null":
		return "", errors.New("processors is not a list of settings by name")
	}
	return strings.Join(slices.Insert(lines, key.Line, indentLines(block, indent)...), "\n"), nil
}

// onlyOwnChanges makes sure that nothing but our processors is different. It
// compares what the YAML means, so a mistake in the text changes above can't
// damage the user's file.
func (e *editor) onlyOwnChanges(before, after string) error {
	a, errA := decode(before)
	b, errB := decode(after)
	if errA != nil {
		return errA
	}
	if errB != nil || !reflect.DeepEqual(e.without(a), e.without(b)) {
		return errors.New("can't change this file without changing other parts of it. Please add the config by hand")
	}
	return nil
}

// without returns the value without our processors.
func (e *editor) without(value any) any {
	switch v := value.(type) {
	case map[string]any:
		result := map[string]any{}
		for key, item := range v {
			item = e.without(item)
			if settings, ok := item.(map[string]any); key == "processors" && (item == nil || ok && len(settings) == 0) {
				continue // empty is the same as missing
			}
			if !slices.Contains(e.own, key) {
				result[key] = item
			}
		}
		return result
	case []any:
		result := []any{}
		for _, item := range v {
			if name, ok := item.(string); !ok || !slices.Contains(e.own, name) {
				result = append(result, e.without(item))
			}
		}
		return result
	case string:
		if docs, err := parse(v); err == nil && len(find(docs)) > 0 {
			if inside, err := decode(v); err == nil {
				return e.without(inside)
			}
		}
	}
	return value
}

// find returns the collector configs, from top to bottom: every part of the
// file that has service.pipelines, wherever it is.
func find(docs []*yaml.Node) []found {
	var result []found
	var walk func(node *yaml.Node, path string)
	walk = func(node *yaml.Node, path string) {
		switch node.Kind {
		case yaml.MappingNode:
			if pipelines := get(node, "service", "pipelines"); pipelines != nil && pipelines.Kind == yaml.MappingNode {
				result = append(result, found{path, node})
				return
			}
			for i := 0; i+1 < len(node.Content); i += 2 {
				walk(node.Content[i+1], strings.TrimPrefix(path+"."+node.Content[i].Value, "."))
			}
		case yaml.SequenceNode, yaml.DocumentNode:
			for _, item := range node.Content {
				walk(item, path)
			}
		case yaml.ScalarNode:
			if node.Style&yaml.LiteralStyle == 0 || !strings.Contains(node.Value, "pipelines:") {
				return
			}
			if inside, err := parse(node.Value); err == nil && len(find(inside)) > 0 {
				result = append(result, found{path, node})
			}
		}
	}
	for _, doc := range docs {
		walk(doc, "")
	}
	return result
}

// scraping returns the names of the metrics pipelines that scrape.
func scraping(config *yaml.Node) []string {
	var names []string
	pipelines := get(config, "service", "pipelines")
	if pipelines == nil {
		return nil
	}
	for i := 0; i+1 < len(pipelines.Content); i += 2 {
		name := pipelines.Content[i].Value
		if kind(name) != "metrics" {
			continue
		}
		receivers := get(pipelines.Content[i+1], "receivers")
		if receivers == nil {
			continue
		}
		if receivers.Kind == yaml.AliasNode {
			receivers = receivers.Alias
		}
		if slices.ContainsFunc(receivers.Content, func(n *yaml.Node) bool {
			return kind(n.Value) == "prometheus" || kind(n.Value) == "prometheus_simple"
		}) {
			names = append(names, name)
		}
	}
	return names
}

// kind returns the part of a name before the slash: "batch" for "batch/2".
func kind(name string) string {
	before, _, _ := strings.Cut(name, "/")
	return before
}

func parse(text string) ([]*yaml.Node, error) {
	var docs []*yaml.Node
	decoder := yaml.NewDecoder(strings.NewReader(text))
	for {
		var doc yaml.Node
		err := decoder.Decode(&doc)
		if errors.Is(err, io.EOF) {
			return docs, nil
		}
		if err != nil {
			return nil, err
		}
		docs = append(docs, &doc)
	}
}

func decode(text string) ([]any, error) {
	var docs []any
	decoder := yaml.NewDecoder(bytes.NewReader([]byte(text)))
	for {
		var doc any
		err := decoder.Decode(&doc)
		if errors.Is(err, io.EOF) {
			return docs, nil
		}
		if err != nil {
			return nil, err
		}
		docs = append(docs, doc)
	}
}

// get follows keys down from a mapping. It returns nil if one is missing.
func get(node *yaml.Node, keys ...string) *yaml.Node {
	for _, key := range keys {
		if node == nil || node.Kind != yaml.MappingNode {
			return nil
		}
		i := indexOf(node, key)
		if i < 0 {
			return nil
		}
		node = node.Content[i+1]
	}
	return node
}

func keyNode(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	if i := indexOf(node, key); i >= 0 {
		return node.Content[i]
	}
	return nil
}

// indexOf returns the place of a key. Keys and values take turns in Content.
func indexOf(node *yaml.Node, key string) int {
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return i
		}
	}
	return -1
}

func indentOf(line string) int { return len(line) - len(strings.TrimLeft(line, " ")) }

func indentLines(lines []string, indent string) []string {
	result := make([]string, len(lines))
	for i, line := range lines {
		if line != "" {
			line = indent + line
		}
		result[i] = line
	}
	return result
}
