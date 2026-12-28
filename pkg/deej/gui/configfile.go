package gui

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Reading and patching config.yaml (ADR-0009, section 5).
//
// yaml.v3 re-encoding a node tree changes the layout (blank lines vanish, comment blocks get blank lines
// between their lines), so the file is never re-encoded. The yaml.v3 node tree only tells us where each entry
// lives; changes are spliced into the original lines. Everything the user didn't change stays byte for byte

const newConfigHeader = "# deej configuration. Written by the settings page, hand-editing is fine.\n" +
	"# Process names are case-insensitive. Slider indexes start at 0.\n"

// entry is one key of a mapping, with the lines it occupies
type entry struct {
	name string
	key  *yaml.Node
	val  *yaml.Node

	// 1-based, inclusive. Trailing blank and comment lines belong to the next entry, not to this one
	start, end int
}

// configDoc is a parsed config.yaml
type configDoc struct {
	lines       []string
	eols        []string // the line ending each original line had ("" for a last line without one)
	eol         string   // the line ending used for lines we add
	trailingEOL bool
	bom         bool

	// the entries of the top-level mapping (none for an empty file)
	top []entry
}

var errNotAMapping = errors.New("the top level of the file is not a key: value mapping")

func parseConfigDoc(data []byte) (*configDoc, error) {
	text := string(data)

	d := &configDoc{eol: "\n"}

	if strings.HasPrefix(text, "\xef\xbb\xbf") {
		d.bom = true
		text = strings.TrimPrefix(text, "\xef\xbb\xbf")
	}

	if strings.Contains(text, "\r\n") {
		d.eol = "\r\n"
	}

	d.trailingEOL = strings.HasSuffix(text, "\n")

	body := strings.TrimSuffix(text, "\n")
	if body != "" || d.trailingEOL {
		d.lines = strings.Split(body, "\n")
		d.eols = make([]string, len(d.lines))

		for i, line := range d.lines {
			d.eols[i] = "\n"
			if strings.HasSuffix(line, "\r") {
				d.eols[i] = "\r\n"
			}

			d.lines[i] = strings.TrimSuffix(line, "\r")
		}

		// the last line has no line ending of its own if the file doesn't end with one
		if !d.trailingEOL {
			d.eols[len(d.eols)-1] = ""
		}
	}

	if d.trailingEOL && body == "" {
		d.lines = []string{""}
		d.eols = []string{d.eol}
	}

	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(text), &doc); err != nil {
		return nil, err
	}

	if doc.Kind == 0 || len(doc.Content) == 0 {
		return d, nil
	}

	root := doc.Content[0]

	if root.Kind == yaml.ScalarNode && root.Tag == "!!null" {
		return d, nil
	}

	if root.Kind != yaml.MappingNode {
		return nil, errNotAMapping
	}

	d.top = computeEntries(root, d.lines, len(d.lines))

	return d, nil
}

// computeEntries finds the line range of every entry of a block mapping. limit is the last line the mapping
// may use (the end of the file, or the end of the entry that contains the mapping)
func computeEntries(m *yaml.Node, lines []string, limit int) []entry {
	entries := make([]entry, 0, len(m.Content)/2)

	for i := 0; i+1 < len(m.Content); i += 2 {
		entries = append(entries, entry{
			name:  strings.ToLower(m.Content[i].Value),
			key:   m.Content[i],
			val:   m.Content[i+1],
			start: m.Content[i].Line,
		})
	}

	for i := range entries {
		end := limit
		if i+1 < len(entries) {
			end = entries[i+1].start - 1
		}

		// blank lines and comments in front of the next entry are its business
		if end > len(lines) {
			end = len(lines)
		}

		for end > entries[i].start && isBlankOrComment(lines[end-1]) {
			end--
		}

		entries[i].end = end
	}

	return entries
}

func isBlankOrComment(line string) bool {
	trimmed := strings.TrimSpace(line)
	return trimmed == "" || strings.HasPrefix(trimmed, "#")
}

func findEntry(entries []entry, name string) (entry, bool) {
	for _, e := range entries {
		if e.name == name {
			return e, true
		}
	}

	return entry{}, false
}

// settings reads the values deej would use, with defaults for what's missing or invalid. It follows how
// pkg/deej/config.go (viper) reads the file, including its quirk of splitting a scalar slider target at spaces
func (d *configDoc) settings() Settings {
	s := DefaultSettings()
	s.SliderMapping = map[string][]string{}

	for _, e := range d.top {
		switch e.name {
		case keySliderMapping:
			s.SliderMapping = mappingFromNode(e.val)

		case keyInvert:
			if v, err := strconv.ParseBool(e.val.Value); err == nil {
				s.InvertSliders = v
			}

		case keyCOMPort:
			if v := strings.TrimSpace(e.val.Value); v != "" {
				s.COMPort = v
			}

		case keyBaudRate:
			if v, err := strconv.Atoi(strings.TrimSpace(e.val.Value)); err == nil && v > 0 {
				s.BaudRate = v
			}

		case keyNoise:
			level := strings.ToLower(strings.TrimSpace(e.val.Value))
			if containsString(noiseLevels, level) {
				s.NoiseReduction = level
			}

		case keyUSBIDs:
			s.USBIDs = stringsFromNode(e.val)

		case keyReconnect:
			if v, err := strconv.Atoi(strings.TrimSpace(e.val.Value)); err == nil && v >= 1 {
				s.ReconnectMaxIntervalSeconds = v
			}

		case keyTimeout:
			if v, err := strconv.Atoi(strings.TrimSpace(e.val.Value)); err == nil && v >= 0 {
				s.ConnectionTimeoutSeconds = v
			}

		case keyController:
			s.Controller.Pins = controllerPinsFromNode(e.val)

		case keyVolumeCurve:
			if e.val.Kind == yaml.ScalarNode && e.val.Tag != "!!null" {
				if name := strings.ToLower(strings.TrimSpace(e.val.Value)); validCurve(name) {
					s.VolumeCurve = name
				}
			}

		case keyVolumeCurveRange:
			if v, ok := curveRangeFromNode(e.val); ok {
				s.VolumeCurveRangeDB = v
			}

		case keySliderCurves:
			s.SliderCurves = curvesFromNode(e.val)
		}
	}

	return s
}

// curveRangeFromNode reads volume_curve_range_db like loadVolumeCurves in pkg/deej/volume_curve.go: a number
// from 10 to 80, anything else counts as absent (deej then uses the default)
func curveRangeFromNode(n *yaml.Node) (float64, bool) {
	if n.Kind != yaml.ScalarNode || n.Tag == "!!null" {
		return 0, false
	}

	text := strings.TrimSpace(n.Value)
	value := 0.0

	if n.Tag == "!!int" {
		whole, err := strconv.ParseInt(text, 0, 64)
		if err != nil {
			return 0, false
		}

		value = float64(whole)
	} else {
		parsed, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return 0, false
		}

		value = parsed
	}

	// NaN fails both comparisons
	if !(value >= minCurveRangeDB && value <= maxCurveRangeDB) {
		return 0, false
	}

	return value, true
}

// curvesFromNode reads slider_curves like loadVolumeCurves: entries with a bad slider number or curve name are
// ignored. Two keys for the same slider ("1" and "01") are resolved like deej does, the later one in sorted order wins
func curvesFromNode(n *yaml.Node) map[string]string {
	out := map[string]string{}

	if n.Kind != yaml.MappingNode {
		return out
	}

	values := map[string]*yaml.Node{}
	keys := []string{}

	for i := 0; i+1 < len(n.Content); i += 2 {
		key := strings.ToLower(n.Content[i].Value)

		if _, dup := values[key]; !dup {
			keys = append(keys, key)
		}

		values[key] = n.Content[i+1]
	}

	sort.Strings(keys)

	for _, key := range keys {
		index, err := strconv.Atoi(strings.TrimSpace(key))
		value := values[key]

		if err != nil || index < 0 || value.Kind != yaml.ScalarNode || value.Tag == "!!null" {
			continue
		}

		if name := strings.ToLower(strings.TrimSpace(value.Value)); validCurve(name) {
			out[strconv.Itoa(index)] = name
		}
	}

	return out
}

// controllerPinsFromNode reads controller.pins the way pkg/deej/config.go does: a list of 1 to 8 different,
// non-negative whole numbers. Anything else counts as absent (deej then warns and uses the firmware defaults)
func controllerPinsFromNode(section *yaml.Node) []int {
	none := []int{}

	if section.Kind != yaml.MappingNode {
		return none
	}

	for i := 0; i+1 < len(section.Content); i += 2 {
		if strings.ToLower(section.Content[i].Value) != keyPins {
			continue
		}

		list := section.Content[i+1]
		if list.Kind != yaml.SequenceNode {
			return none
		}

		pins := []int{}

		for _, item := range list.Content {
			value, err := strconv.ParseInt(strings.TrimSpace(item.Value), 0, 32)
			if item.Kind != yaml.ScalarNode || item.Tag != "!!int" || err != nil {
				return none
			}

			pins = append(pins, int(value))
		}

		if len(validatePins(pins, ControllerInfo{})) > 0 || len(pins) == 0 {
			return none
		}

		return pins
	}

	return none
}

// stringsFromNode reads a list of strings the way viper's GetStringSlice does
func stringsFromNode(n *yaml.Node) []string {
	out := []string{}

	switch n.Kind {
	case yaml.ScalarNode:
		out = append(out, strings.Fields(n.Value)...)

	case yaml.SequenceNode:
		for _, item := range n.Content {
			if item.Kind == yaml.ScalarNode && strings.TrimSpace(item.Value) != "" {
				out = append(out, strings.TrimSpace(item.Value))
			}
		}
	}

	return out
}

func mappingFromNode(n *yaml.Node) map[string][]string {
	out := map[string][]string{}

	if n.Kind != yaml.MappingNode {
		return out
	}

	for i := 0; i+1 < len(n.Content); i += 2 {
		index, err := strconv.Atoi(strings.TrimSpace(n.Content[i].Value))
		if err != nil || index < 0 {
			continue
		}

		// viper reads a scalar as one target (device names have spaces), a list as its elements
		var targets []string

		if value := n.Content[i+1]; value.Kind == yaml.ScalarNode {
			if text := strings.TrimSpace(value.Value); text != "" && value.Tag != "!!null" {
				targets = []string{text}
			}
		} else {
			targets = stringsFromNode(value)
		}

		if len(targets) > 0 {
			out[strconv.Itoa(index)] = targets
		}
	}

	return out
}

// edit replaces lines start..end (1-based, inclusive) with lines. An insertion has end == start-1 and puts
// the lines in front of line start
type edit struct {
	start, end int
	lines      []string
	seq        int
}

// patchConfig returns data changed so that it holds want. Only values that differ from what data already
// says are touched. If data has no entries at all (new or empty file), everything is written
func patchConfig(data []byte, want Settings) (out []byte, changed bool, err error) {
	d, err := parseConfigDoc(data)
	if err != nil {
		return nil, false, err
	}

	p := &patcher{doc: d, edits: nil}
	current := d.settings()
	fresh := len(d.top) == 0

	p.mapping(current, want, fresh)
	p.scalar(keyInvert, strconv.FormatBool(want.InvertSliders), current.InvertSliders != want.InvertSliders || fresh)
	p.scalar(keyCOMPort, renderScalar(want.COMPort), current.COMPort != want.COMPort || fresh)
	p.scalar(keyBaudRate, strconv.Itoa(want.BaudRate), current.BaudRate != want.BaudRate || fresh)
	p.scalar(keyNoise, renderScalar(want.NoiseReduction), current.NoiseReduction != want.NoiseReduction || fresh)
	p.usbIDs(current, want, fresh)
	p.scalar(keyReconnect, strconv.Itoa(want.ReconnectMaxIntervalSeconds),
		current.ReconnectMaxIntervalSeconds != want.ReconnectMaxIntervalSeconds || fresh)
	p.scalar(keyTimeout, strconv.Itoa(want.ConnectionTimeoutSeconds),
		current.ConnectionTimeoutSeconds != want.ConnectionTimeoutSeconds || fresh)
	p.controller(current, want)

	// the curve keys are only written when the file doesn't already say the same, also in a new file, so that a
	// file for the default curve stays free of them
	p.scalar(keyVolumeCurve, renderScalar(want.VolumeCurve), current.VolumeCurve != want.VolumeCurve)
	p.scalar(keyVolumeCurveRange, strconv.FormatFloat(want.VolumeCurveRangeDB, 'f', -1, 64),
		current.VolumeCurveRangeDB != want.VolumeCurveRangeDB)
	p.sliderCurves(current, want)

	if len(p.edits) == 0 {
		return data, false, nil
	}

	patched := d.apply(p.edits, fresh)

	// never write something that doesn't say what the user asked for
	check, err := parseConfigDoc(patched)
	if err != nil {
		return nil, false, fmt.Errorf("the patched file doesn't parse: %w", err)
	}

	if got := check.settings(); !equalSettings(got, want) {
		return nil, false, fmt.Errorf("the patched file doesn't read back as requested: %+v", got)
	}

	return patched, true, nil
}

type patcher struct {
	doc   *configDoc
	edits []edit
}

func (p *patcher) add(start, end int, lines []string) {
	p.edits = append(p.edits, edit{start: start, end: end, lines: lines, seq: len(p.edits)})
}

// appendAtEnd adds lines at the end of the file
func (p *patcher) appendAtEnd(lines []string) {
	p.add(len(p.doc.lines)+1, len(p.doc.lines), lines)
}

// scalar sets a top-level key to a single-line value
func (p *patcher) scalar(key string, rendered string, differs bool) {
	if !differs {
		return
	}

	e, ok := findEntry(p.doc.top, key)
	if !ok {
		p.appendAtEnd([]string{key + ": " + rendered})
		return
	}

	// key: value  # comment, all on one line: swap just the value
	if e.start == e.end && e.val.Line == e.key.Line && e.val.Kind == yaml.ScalarNode && e.val.Value != "" {
		line := p.doc.lines[e.start-1]
		runes := []rune(line)
		from := e.val.Column - 1
		to := scalarEnd(runes, from, e.val.Style)

		if from >= 0 && from <= to && to <= len(runes) {
			p.add(e.start, e.end, []string{string(runes[:from]) + rendered + string(runes[to:])})
			return
		}
	}

	p.add(e.start, e.end, withLineComment([]string{key + ": " + rendered}, entryComment(e)))
}

// usbIDs sets usb_ids. An empty list is written as [] for an existing key so that comments around it stay
func (p *patcher) usbIDs(current, want Settings, fresh bool) {
	if equalStrings(current.USBIDs, want.USBIDs) && !(fresh && len(want.USBIDs) > 0) {
		return
	}

	e, ok := findEntry(p.doc.top, keyUSBIDs)

	if len(want.USBIDs) == 0 {
		if ok {
			p.add(e.start, e.end, withLineComment([]string{keyUSBIDs + ": []"}, entryComment(e)))
		}

		return
	}

	lines := []string{keyUSBIDs + ":"}
	for _, id := range want.USBIDs {
		lines = append(lines, "  - "+quoteDouble(id))
	}

	if ok {
		p.add(e.start, e.end, withLineComment(lines, entryComment(e)))
	} else {
		p.appendAtEnd(lines)
	}
}

// renderPins renders the slider pins as a flow sequence: [0, 1, 2]
func renderPins(pins []int) string {
	items := make([]string, len(pins))
	for i, pin := range pins {
		items[i] = strconv.Itoa(pin)
	}

	return "[" + strings.Join(items, ", ") + "]"
}

// controller sets controller.pins. No pins means the firmware defaults: the key goes away, and the section
// with it if nothing else is in there
func (p *patcher) controller(current, want Settings) {
	if equalInts(current.Controller.Pins, want.Controller.Pins) {
		return
	}

	pins := want.Controller.Pins

	e, ok := findEntry(p.doc.top, keyController)
	if !ok {
		if len(pins) > 0 {
			p.appendAtEnd([]string{keyController + ":", "  " + keyPins + ": " + renderPins(pins)})
		}

		return
	}

	// "controller:" with nothing in it, "controller: {pins: [...]}", or something that isn't a mapping at all:
	// write the section new. Other keys of a flow mapping are kept
	if e.val.Kind != yaml.MappingNode || e.val.Style&yaml.FlowStyle != 0 {
		var lines []string

		if len(pins) > 0 {
			lines = append(lines, keyController+":", "  "+keyPins+": "+renderPins(pins))
		}

		if e.val.Kind == yaml.MappingNode {
			others := otherSectionLines(e.val, "  ")

			if len(others) > 0 && len(lines) == 0 {
				lines = append(lines, keyController+":")
			}

			lines = append(lines, others...)
		}

		p.add(e.start, e.end, withLineComment(lines, entryComment(e)))

		return
	}

	entries := computeEntries(e.val, p.doc.lines, e.end)
	old, hasPins := findEntry(entries, keyPins)

	switch {
	case len(pins) == 0:
		switch {
		case !hasPins:
		case len(entries) == 1:
			p.add(e.start, e.end, nil)
		default:
			p.add(old.start, old.end, nil)
		}

	case hasPins:
		indent := strings.Repeat(" ", old.key.Column-1)
		p.add(old.start, old.end, withLineComment([]string{indent + keyPins + ": " + renderPins(pins)}, entryComment(old)))

	default:
		indent := strings.Repeat(" ", entries[0].key.Column-1)
		after := entries[len(entries)-1].end
		p.add(after+1, after, []string{indent + keyPins + ": " + renderPins(pins)})
	}
}

// otherSectionLines renders the keys of a flow mapping other than pins as block lines
func otherSectionLines(section *yaml.Node, indent string) []string {
	rest := &yaml.Node{Kind: yaml.MappingNode}

	for i := 0; i+1 < len(section.Content); i += 2 {
		if strings.ToLower(section.Content[i].Value) != keyPins {
			rest.Content = append(rest.Content, section.Content[i], section.Content[i+1])
		}
	}

	if len(rest.Content) == 0 {
		return nil
	}

	out, err := yaml.Marshal(rest)
	if err != nil {
		return nil
	}

	var lines []string
	for _, line := range strings.Split(strings.TrimRight(string(out), "\r\n"), "\n") {
		lines = append(lines, indent+line)
	}

	return lines
}

// mapping updates slider_mapping slider by slider
func (p *patcher) mapping(current, want Settings, fresh bool) {
	if equalMappings(current.SliderMapping, want.SliderMapping) && !fresh {
		return
	}

	p.sliderSection(keySliderMapping, current.SliderMapping, want.SliderMapping, false)
}

// sliderCurves updates slider_curves, the same way as slider_mapping. No entries means the key goes away
func (p *patcher) sliderCurves(current, want Settings) {
	if equalCurves(current.SliderCurves, want.SliderCurves) {
		return
	}

	asLists := func(curves map[string]string) map[string][]string {
		out := map[string][]string{}
		for key, name := range curves {
			out[key] = []string{name}
		}

		return out
	}

	p.sliderSection(keySliderCurves, asLists(current.SliderCurves), asLists(want.SliderCurves), true)
}

// sliderSection updates a section of the file whose keys are slider numbers, entry by entry. With
// dropWhenEmpty the whole section is removed when nothing is left, otherwise it becomes "key: {}"
func (p *patcher) sliderSection(sectionKey string, currentMap, wantMap map[string][]string, dropWhenEmpty bool) {
	e, ok := findEntry(p.doc.top, sectionKey)
	if !ok {
		if len(wantMap) > 0 || !dropWhenEmpty {
			p.appendAtEnd(renderMappingBlock(sectionKey, wantMap))
		}

		return
	}

	if len(wantMap) == 0 && dropWhenEmpty {
		p.add(e.start, e.end, nil)
		return
	}

	// patch slider by slider if there is a block mapping to patch, otherwise write the whole thing
	if e.val.Kind != yaml.MappingNode || e.val.Style&yaml.FlowStyle != 0 || len(e.val.Content) == 0 ||
		len(wantMap) == 0 {

		p.add(e.start, e.end, withLineComment(renderMappingBlock(sectionKey, wantMap), entryComment(e)))
		return
	}

	sliders := computeEntries(e.val, p.doc.lines, e.end)
	indent := strings.Repeat(" ", sliders[0].key.Column-1)

	byIndex := map[int]entry{}
	for _, s := range sliders {
		if index, err := strconv.Atoi(strings.TrimSpace(s.key.Value)); err == nil {
			byIndex[index] = s
		}
	}

	for _, key := range sortedSliderKeys(currentMap) {
		if _, stays := wantMap[key]; !stays {
			index, _ := strconv.Atoi(key)
			if s, ok := byIndex[index]; ok {
				p.add(s.start, s.end, nil)
			}
		}
	}

	for _, key := range sortedSliderKeys(wantMap) {
		targets := wantMap[key]
		index, _ := strconv.Atoi(key)

		old, exists := byIndex[index]
		if exists && equalStrings(currentMap[key], targets) {
			continue
		}

		if exists {
			p.add(old.start, old.end, withLineComment(renderSlider(indent, key, targets, oldNode(old.val, dropWhenEmpty)), entryComment(old)))
			continue
		}

		// new slider: after the closest smaller one, or first in the mapping
		after := e.start
		best := -1

		for i, s := range byIndex {
			if i < index && i > best {
				best = i
				after = s.end
			}
		}

		p.add(after+1, after, renderSlider(indent, key, targets, nil))
	}
}

// renderSlider renders the lines of one slider_mapping entry. An existing entry's list style is kept
func renderSlider(indent string, key string, targets []string, old *yaml.Node) []string {
	asList := len(targets) > 1
	flow := false

	if old != nil && old.Kind == yaml.SequenceNode {
		asList = true
		flow = old.Style&yaml.FlowStyle != 0
	}

	if !asList {
		return []string{indent + key + ": " + renderScalar(targets[0])}
	}

	if flow {
		items := make([]string, len(targets))
		for i, target := range targets {
			items[i] = renderScalar(target)
		}

		return []string{indent + key + ": [" + strings.Join(items, ", ") + "]"}
	}

	lines := []string{indent + key + ":"}
	for _, target := range targets {
		lines = append(lines, indent+"  - "+renderScalar(target))
	}

	return lines
}

// oldNode is the existing value node whose list style renderSlider keeps. Scalar-only sections have none
func oldNode(n *yaml.Node, scalarOnly bool) *yaml.Node {
	if scalarOnly {
		return nil
	}

	return n
}

func renderMappingBlock(sectionKey string, m map[string][]string) []string {
	if len(m) == 0 {
		return []string{sectionKey + ": {}"}
	}

	lines := []string{sectionKey + ":"}
	for _, key := range sortedSliderKeys(m) {
		lines = append(lines, renderSlider("  ", key, m[key], nil)...)
	}

	return lines
}

// renderScalar renders a string for YAML, quoting it if it has to be
func renderScalar(s string) string {
	out, err := yaml.Marshal(s)
	if err != nil {
		return quoteDouble(s)
	}

	text := strings.TrimRight(string(out), "\r\n")

	// block scalars and anything spanning lines are not what we want in a one-line value
	if strings.ContainsAny(text, "\r\n") {
		return quoteDouble(s)
	}

	return text
}

func quoteDouble(s string) string {
	var b strings.Builder

	b.WriteByte('"')

	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		default:
			b.WriteRune(r)
		}
	}

	b.WriteByte('"')

	return b.String()
}

// scalarEnd returns the rune index just behind the scalar that starts at from
func scalarEnd(runes []rune, from int, style yaml.Style) int {
	if from < 0 || from >= len(runes) {
		return from
	}

	switch {
	case style&yaml.DoubleQuotedStyle != 0:
		for i := from + 1; i < len(runes); i++ {
			if runes[i] == '\\' {
				i++
			} else if runes[i] == '"' {
				return i + 1
			}
		}

	case style&yaml.SingleQuotedStyle != 0:
		for i := from + 1; i < len(runes); i++ {
			if runes[i] == '\'' {
				if i+1 < len(runes) && runes[i+1] == '\'' {
					i++
					continue
				}

				return i + 1
			}
		}

	default:
		end := len(runes)

		for i := from; i < len(runes); i++ {
			if runes[i] == '#' && i > from && (runes[i-1] == ' ' || runes[i-1] == '\t') {
				end = i
				break
			}
		}

		for end > from && (runes[end-1] == ' ' || runes[end-1] == '\t') {
			end--
		}

		return end
	}

	return len(runes)
}

// entryComment returns the comment that trails the first line of an entry ("# text"), or ""
func entryComment(e entry) string {
	if e.key.LineComment != "" {
		return e.key.LineComment
	}

	if e.val.Line == e.key.Line {
		return e.val.LineComment
	}

	return ""
}

func withLineComment(lines []string, comment string) []string {
	if comment != "" && len(lines) > 0 {
		lines[0] += "  " + comment
	}

	return lines
}

// apply performs the edits and joins the lines
func (d *configDoc) apply(edits []edit, fresh bool) []byte {
	sort.SliceStable(edits, func(i, j int) bool {
		if edits[i].start != edits[j].start {
			return edits[i].start < edits[j].start
		}

		// insertions go in front of a replacement that starts at the same line
		insertI, insertJ := edits[i].end < edits[i].start, edits[j].end < edits[j].start
		if insertI != insertJ {
			return insertI
		}

		return edits[i].seq < edits[j].seq
	})

	// every output line remembers its own ending, so that lines nobody touched keep theirs byte for byte
	type outLine struct{ text, eol string }

	var out []outLine

	if fresh && len(d.lines) == 0 {
		for _, header := range strings.Split(strings.TrimSuffix(newConfigHeader, "\n"), "\n") {
			out = append(out, outLine{header, d.eol})
		}
	}

	next := 0
	skipUntil := 0

	for lineNo := 1; lineNo <= len(d.lines)+1; lineNo++ {

		// insertions and replacements that begin here
		for next < len(edits) && edits[next].start == lineNo {
			e := edits[next]
			for _, line := range e.lines {
				out = append(out, outLine{line, d.eol})
			}

			if e.end >= e.start && e.end > skipUntil {
				skipUntil = e.end
			}

			next++
		}

		if lineNo > len(d.lines) {
			break
		}

		if lineNo <= skipUntil {
			continue
		}

		out = append(out, outLine{d.lines[lineNo-1], d.eols[lineNo-1]})
	}

	var text strings.Builder

	if d.bom {
		text.WriteString("\xef\xbb\xbf")
	}

	for i, line := range out {
		eol := line.eol

		switch {
		case i == len(out)-1:
			// a file that didn't end with a line ending doesn't get one
			eol = d.eol
			if !d.trailingEOL && len(d.lines) > 0 {
				eol = ""
			}

		case eol == "":
			eol = d.eol
		}

		text.WriteString(line.text)
		text.WriteString(eol)
	}

	return []byte(text.String())
}
