package raster

import "testing"

func TestScreenRenderRGBA(t *testing.T) {
	s := NewScreen(80, 24)
	s.Feed([]byte("\x1b[44mhello\x1b[K\r\n\uE0B0 ┌─┐"))
	img := s.RenderRGBA(1280, 720)
	if img.Bounds().Dx() != 1280 || img.Bounds().Dy() != 720 {
		t.Fatalf("unexpected image bounds: %v", img.Bounds())
	}
}
