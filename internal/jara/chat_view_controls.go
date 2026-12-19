package jara

import (
	"strings"

	"github.com/rivo/uniseg"
	"krystof.liskovec/jara/internal/textutil"
)

// chatControls are the controls below the input box: the model and
// reasoning, the context meter and auto mode, with key hints or the
// changes badge at the right when they fit. Each text is kept as shown so
// taps find it.
type chatControls struct {
	lines             []string
	model, reasoning  string
	meter, auto, keys string
	badge             string // the collapsed changes badge, as shown
	place             string // the dot and machine where the border carries them
}

// layoutChatControls fits the controls to width. Key labels go first when
// the row is too narrow, before anything else is cut; short screens carry
// the controls in the input border instead.
func layoutChatControls(model chatViewModel, width int, short, narrow bool) chatControls {
	c := chatControls{
		model:     compactChatModelText(textutil.SanitizeText(model.ControlModel), 24),
		reasoning: compactChatModelText(textutil.SanitizeText(model.ControlReasoning), 20),
		auto:      chatAutoModeLabel(model.ControlAutoOff),
		meter:     textutil.SanitizeText(model.ControlContext),
	}
	if narrow || short {
		c.auto, _, _ = strings.Cut(c.auto, " ") // just the glyph fits
	}
	if host := compactChatModelText(textutil.SanitizeText(model.ControlHost), 24); host != "" {
		c.place = chatHeaderDot + " " + host
	} else if model.Header.Link != "" && model.Header.Link != chatLinkConnected {
		c.place = chatHeaderDot + " " + model.Header.Link
	}
	if short {
		return c
	}
	extras := ""
	if c.meter != "" {
		extras = "  ◔ Context " + c.meter
	}
	build := func(labels bool) (modelControl, autoControl string) {
		_, modelControl = chatModelControl(c.model, c.reasoning)
		autoControl = "  " + c.auto
		if labels {
			modelControl += " (F2/F3)"
			autoControl += " (Shift+Tab)"
		}
		return modelControl, autoControl
	}
	labels := !narrow
	modelControl, autoControl := build(labels)
	if labels && uniseg.StringWidth(" "+modelControl+extras+autoControl) > width-1 {
		labels = false // drop the key labels before anything else is cut
		modelControl, autoControl = build(false)
	}
	controls := modelControl + extras + autoControl
	c.lines = []string{controls}
	if uniseg.StringWidth(" "+controls) > width-1 {
		// Shorten the model so the auto-mode control stays on screen.
		if over := uniseg.StringWidth(" "+modelControl+autoControl) - (width - 1); over > 0 {
			c.model = fitChatView(c.model, uniseg.StringWidth(c.model)-over)
			modelControl, autoControl = build(false)
		}
		c.lines = []string{modelControl + autoControl}
		if extras != "" {
			c.lines = append(c.lines, strings.TrimSpace(extras))
		}
	}
	// At the right: the changes badge, or else the key hints that fit.
	first := " " + fitChatView(c.lines[0], width-2)
	room := width - uniseg.StringWidth(first) - 4
	if badge := textutil.SanitizeText(model.ChangesBadge); badge != "" {
		if labels && uniseg.StringWidth(badge+" (F4)") <= room {
			badge += " (F4)"
		}
		if uniseg.StringWidth(badge) <= room {
			c.badge = badge
		}
	} else {
		hints := chatKeyHints
		if narrow {
			hints = chatPhoneHints
		}
		c.keys = chatHintText(hints, room)
	}
	return c
}

// paintChatControls paints the control rows from row on and adds their tap
// targets.
func paintChatControls(frame *chatFrame, row int, c chatControls, width int, palette menuPalette, color bool) {
	for index, control := range c.lines {
		line := " " + fitChatView(control, width-2)
		if index == 0 {
			line = joinChatRight(line, strings.TrimSpace(c.badge+c.keys)+" ", width)
		}
		frame.Lines[row] = paintChatViewLine(line, "controls", "", false, width, palette, color)
		frame.addTarget(row, line, "◈ "+c.model, "model")
		frame.addTargetAfter(row, line, "◈ "+c.model, c.reasoning, "reasoning")
		frame.addTarget(row, line, c.auto, "auto")
		if index == 0 && c.badge != "" {
			frame.addTarget(row, line, c.badge, "diff")
		}
		row++
	}
}

// chatChromeCache keeps the header and control rows as last painted: they
// change rarely, while the frame is redrawn for every streamed word and
// animation step. The terminal owns one; a nil cache paints every time.
type chatChromeCache struct {
	controlsKey chatChromeKey
	controls    chatControls
	painted     []string
	targets     []chatTapTarget // rows counted from the first control row

	headerKey  chatChromeKey
	header     string
	headerRow  chatHeaderRow
	headerTaps []chatTapTarget
}

type chatChromeKey struct {
	model, reasoning, context, host, badge string
	header                                 chatHeader
	autoOff, short, narrow, color          bool
	width                                  int
	palette                                menuPalette
}

func chatChromeKeyFor(model chatViewModel, width int, short, narrow bool, palette menuPalette, color bool) chatChromeKey {
	return chatChromeKey{model: model.ControlModel, reasoning: model.ControlReasoning, context: model.ControlContext,
		host: model.ControlHost, badge: model.ChangesBadge, header: model.Header, autoOff: model.ControlAutoOff,
		short: short, narrow: narrow, color: color, width: width, palette: palette}
}

// layout returns the controls laid out, from the cache when nothing changed.
func (c *chatChromeCache) layout(model chatViewModel, key chatChromeKey) chatControls {
	if c == nil {
		return layoutChatControls(model, key.width, key.short, key.narrow)
	}
	if c.controlsKey != key || c.painted == nil {
		c.controlsKey, c.controls, c.painted = key, layoutChatControls(model, key.width, key.short, key.narrow), nil
	}
	return c.controls
}

// paintControls paints the control rows from row on, reusing the rows
// painted last time when the controls are the same.
func (c *chatChromeCache) paintControls(frame *chatFrame, row int, controls chatControls, width int, palette menuPalette, color bool) {
	if c == nil {
		paintChatControls(frame, row, controls, width, palette, color)
		return
	}
	if c.painted == nil {
		scratch := chatFrame{Lines: make([]string, len(controls.lines))}
		paintChatControls(&scratch, 0, controls, width, palette, color)
		c.painted, c.targets = scratch.Lines, scratch.Targets
	}
	copy(frame.Lines[row:], c.painted)
	for _, target := range c.targets {
		target.row += row
		frame.Targets = append(frame.Targets, target)
	}
}

// paintHeader paints the header row, reusing the last one when it is the
// same.
func (c *chatChromeCache) paintHeader(frame *chatFrame, row int, model chatViewModel, key chatChromeKey, palette menuPalette, color bool) {
	if c == nil || c.headerKey != key || c.header == "" {
		header := chatHeaderLayout(model.Header, model.ControlHost, key.width)
		scratch := chatFrame{Lines: []string{paintChatHeader(header, model.Header.Link, key.width, palette, color)}}
		scratch.addTarget(0, header.text(), header.place, "remote")
		if c == nil {
			frame.Lines[row] = scratch.Lines[0]
			for _, target := range scratch.Targets {
				target.row = row
				frame.Targets = append(frame.Targets, target)
			}
			return
		}
		c.headerKey, c.header, c.headerRow, c.headerTaps = key, scratch.Lines[0], header, scratch.Targets
	}
	frame.Lines[row] = c.header
	for _, target := range c.headerTaps {
		target.row = row
		frame.Targets = append(frame.Targets, target)
	}
}
