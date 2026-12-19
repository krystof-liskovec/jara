// Package theme is Jara's one palette: the semantic colors the launcher's
// menus and the chat window both draw with, so opening a conversation keeps
// the app's look. Each half turns the palette into its own styles: Lip Gloss
// colors in internal/tui, SGR sequences in internal/jara.
package theme

import (
	"fmt"
	"os"
	"strings"
	"time"
)

// RGB is a 24-bit color.
type RGB struct{ R, G, B uint8 }

// Hex formats c as #RRGGBB.
func (c RGB) Hex() string { return fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B) }

// SGR formats c as the "r;g;b" of a 24-bit SGR sequence.
func (c RGB) SGR() string { return fmt.Sprintf("%d;%d;%d", c.R, c.G, c.B) }

// RGBA lets an RGB serve as an image/color.Color, which Lip Gloss takes.
func (c RGB) RGBA() (r, g, b, a uint32) {
	return uint32(c.R) * 0x101, uint32(c.G) * 0x101, uint32(c.B) * 0x101, 0xFFFF
}

// Brightness is the perceived brightness of c, 0 to 255.
func (c RGB) Brightness() int { return (299*int(c.R) + 587*int(c.G) + 114*int(c.B)) / 1000 }

// Light reports whether dark text reads better on c than light text.
func (c RGB) Light() bool { return c.Brightness() > 115 }

// Mix blends portion (0 to 1) of to into from.
func Mix(from, to RGB, portion float64) RGB {
	mix := func(a, b uint8) uint8 { return uint8(float64(a)*(1-portion) + float64(b)*portion + 0.5) }
	return RGB{mix(from.R, to.R), mix(from.G, to.G), mix(from.B, to.B)}
}

// Palette names colors by meaning. Background is the terminal's own (or a
// stand-in when it cannot be read); Surface sets menus apart from it;
// Selection marks the chosen row on either.
type Palette struct {
	Dark bool

	Background, Surface, Selection, Border RGB
	Text, Muted, Faint                     RGB

	Accent RGB // actions, the selection bar, Jara's own voice
	Local  RGB // runs on this device; the user's own words
	Remote RGB // runs on another machine
	Busy   RGB // a turn is running
	Warn   RGB // needs attention
	Error  RGB // failed, or removes something
}

// The fixed colors of each palette; ForBackground derives the surfaces.
var (
	dark = Palette{Dark: true,
		Background: RGB{0x1C, 0x1F, 0x24},
		Text:       RGB{0xE4, 0xE4, 0xE7}, Muted: RGB{0x91, 0x98, 0xA1}, Faint: RGB{0x5C, 0x63, 0x6E},
		Accent: RGB{0xF5, 0xA7, 0x42}, Local: RGB{0x7F, 0xD8, 0x8F}, Remote: RGB{0x7A, 0xA2, 0xF7},
		Busy: RGB{0xF5, 0xA7, 0x42}, Warn: RGB{0xF7, 0x76, 0x8E}, Error: RGB{0xE8, 0x5C, 0x5C},
	}
	light = Palette{
		Background: RGB{0xFF, 0xFF, 0xFF},
		Text:       RGB{0x1F, 0x23, 0x28}, Muted: RGB{0x59, 0x63, 0x6E}, Faint: RGB{0x8C, 0x95, 0x9F},
		Accent: RGB{0xBC, 0x4C, 0x00}, Local: RGB{0x1A, 0x7F, 0x37}, Remote: RGB{0x09, 0x69, 0xDA},
		Busy: RGB{0xBC, 0x4C, 0x00}, Warn: RGB{0xCF, 0x22, 0x2E}, Error: RGB{0xBE, 0x28, 0x28},
	}
)

// Dark is the palette for a dark terminal of unknown color.
func Dark() Palette { return ForBackground(dark.Background) }

// Light is the palette for a light terminal of unknown color.
func Light() Palette { return ForBackground(light.Background) }

// ForBackground is the palette for a terminal whose background is
// background: dark or light text by its brightness, with surfaces, the
// selection and borders blended from it so they sit on it at any shade.
func ForBackground(background RGB) Palette {
	p, edge, strength := dark, RGB{0xFF, 0xFF, 0xFF}, 0.10
	if background.Light() {
		p, edge, strength = light, RGB{0, 0, 0}, 0.07
	}
	p.Background = background
	p.Surface = Mix(background, edge, strength)
	p.Selection = Mix(p.Surface, p.Accent, 0.24)
	p.Border = Mix(background, p.Text, 0.22)
	return p
}

// Forced reports a palette chosen with JARA_THEME=dark or light, which
// overrides the terminal's background.
func Forced() (p Palette, forced bool) {
	switch strings.ToLower(os.Getenv("JARA_THEME")) {
	case "dark":
		return Dark(), true
	case "light":
		return Light(), true
	}
	return Dark(), false
}

// NoColor reports NO_COLOR or a dumb terminal: draw without color.
func NoColor() bool { return os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" }

// Spinner is the one spinner every Jara screen shows while it waits: draw
// SpinnerFrame(now), or step through it every SpinnerInterval.
var Spinner = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// SpinnerInterval is how long each Spinner frame shows.
const SpinnerInterval = 100 * time.Millisecond

// SpinnerFrame is the Spinner frame to show at now, so every spinner on
// screen turns together whatever redraws it.
func SpinnerFrame(now time.Time) string {
	return Spinner[int(now.UnixMilli()/SpinnerInterval.Milliseconds())%len(Spinner)]
}
