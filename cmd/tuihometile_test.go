package cmd

import "testing"

// A selected tile's border must not be bold: bold box-drawing characters
// come out narrower than their cell in some fonts (xterm.js on
// onctl.sh/play draws them from the font), and the border breaks into
// dashes. It keeps the title's aqua to show the selection.
func TestSelectedTileBorderNotBold(t *testing.T) {
	if selectedBorder.GetBold() {
		t.Error("selectedBorder is bold")
	}
	if selectedBorder.GetForeground() != k9s.title.GetForeground() {
		t.Errorf("selectedBorder is %v, want the title's colour %v", selectedBorder.GetForeground(), k9s.title.GetForeground())
	}
}
