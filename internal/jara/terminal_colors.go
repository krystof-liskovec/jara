package jara

import (
	"fmt"
	"os"
	"strconv"
)

type terminalRGB struct{ r, g, b byte }

var fallbackTerminalBackground = terminalRGB{38, 38, 38}

func parseTerminalBackground(value string) (terminalRGB, bool, error) {
	if value == "" {
		return terminalRGB{}, false, nil
	}
	if len(value) != 7 || value[0] != '#' {
		return terminalRGB{}, false, fmt.Errorf("JARA_TERMINAL_BACKGROUND must be a six-digit RGB color such as #262626")
	}
	var color terminalRGB
	parts := []*byte{&color.r, &color.g, &color.b}
	for i, target := range parts {
		component, err := strconv.ParseUint(value[1+i*2:3+i*2], 16, 8)
		if err != nil {
			return terminalRGB{}, false, fmt.Errorf("invalid JARA_TERMINAL_BACKGROUND %q", value)
		}
		*target = byte(component)
	}
	return color, true, nil
}

// terminalBackground is the background JARA_TERMINAL_BACKGROUND names, for
// terminals that do not answer the color query, or a dark gray.
func terminalBackground() (terminalRGB, error) {
	color, set, err := parseTerminalBackground(os.Getenv("JARA_TERMINAL_BACKGROUND"))
	if err != nil || !set {
		return fallbackTerminalBackground, err
	}
	return color, nil
}

func (c terminalRGB) foreground() terminalRGB {
	if (299*int(c.r)+587*int(c.g)+114*int(c.b))/1000 > 128 {
		return terminalRGB{32, 32, 32}
	}
	return terminalRGB{208, 208, 208}
}
