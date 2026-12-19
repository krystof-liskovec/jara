package theme

import (
	"testing"
	"time"
)

func TestPaletteFollowsTheBackground(t *testing.T) {
	for _, background := range []RGB{{5, 7, 10}, {38, 38, 38}, {128, 128, 128}, {198, 198, 198}, {250, 250, 250}} {
		p := ForBackground(background)
		if p.Background != background || p.Surface == background || p.Selection == p.Surface {
			t.Fatalf("surfaces on %v do not stand apart: %+v", background, p)
		}
		if p.Dark == background.Light() {
			t.Fatalf("%v got the wrong text colors", background)
		}
		if contrast := p.Text.Brightness() - background.Brightness(); contrast*contrast < 80*80 {
			t.Fatalf("text on %v is hard to read: %v", background, p.Text)
		}
	}
	if Dark().Accent.Hex() != "#F5A742" || Light().Accent.Hex() != "#BC4C00" || Dark().Remote.SGR() != "122;162;247" {
		t.Fatalf("accent %s, light accent %s, remote %s", Dark().Accent.Hex(), Light().Accent.Hex(), Dark().Remote.SGR())
	}
}

func TestJaraThemeForcesAPalette(t *testing.T) {
	t.Setenv("JARA_THEME", "Light")
	if p, forced := Forced(); !forced || p.Dark {
		t.Fatal("JARA_THEME=Light did not force the light palette")
	}
	t.Setenv("JARA_THEME", "")
	if _, forced := Forced(); forced {
		t.Fatal("no JARA_THEME forced a palette")
	}
}

func TestSpinnerTurnsWithTheClock(t *testing.T) {
	start := time.UnixMilli(0)
	if SpinnerFrame(start) != Spinner[0] || SpinnerFrame(start.Add(SpinnerInterval)) != Spinner[1] ||
		SpinnerFrame(start.Add(SpinnerInterval*time.Duration(len(Spinner)))) != Spinner[0] {
		t.Fatal("spinner frames do not follow the clock")
	}
}
