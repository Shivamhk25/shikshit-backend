package gallery

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"testing"
)

func marked(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.NRGBA{R: 255, A: 255}) // top-left is red, everything else black
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if x+y > 0 {
				img.Set(x, y, color.NRGBA{A: 255})
			}
		}
	}
	return img
}

// Each EXIF orientation must put the red top-left pixel where a viewer following the tag would see it.
func TestOrientMovesThePixelWhereTheTagSays(t *testing.T) {
	const w, h = 4, 2
	for o, want := range map[int]image.Point{1: {0, 0}, 2: {w - 1, 0}, 3: {w - 1, h - 1}, 4: {0, h - 1}, 5: {0, 0}, 6: {h - 1, 0}, 7: {h - 1, w - 1}, 8: {0, w - 1}} {
		got := orient(marked(w, h), o)
		if o >= 5 && (got.Bounds().Dx() != h || got.Bounds().Dy() != w) {
			t.Errorf("orientation %d: size %v, want %dx%d", o, got.Bounds(), h, w)
		}
		if r, _, _, _ := got.At(want.X, want.Y).RGBA(); r>>8 != 255 {
			t.Errorf("orientation %d: the red pixel is not at %v", o, want)
		}
	}
}

func TestCleanRefusesWhatIsNotAJPEGOrPNG(t *testing.T) {
	var g bytes.Buffer
	if err := gif.Encode(&g, marked(8, 8), nil); err != nil {
		t.Fatal(err)
	}
	var j bytes.Buffer
	if err := jpeg.Encode(&j, marked(8, 8), nil); err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string][]byte{
		"gif": g.Bytes(), "empty": nil, "text": []byte("<html></html>"), "truncated jpeg": j.Bytes()[:j.Len()/2],
		"webp header": append([]byte("RIFF\x10\x00\x00\x00WEBPVP8 "), make([]byte, 40)...),
	} {
		if _, err := clean(b); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if c, err := clean(j.Bytes()); err != nil || c.ContentType != "image/jpeg" || len(c.Thumb) == 0 {
		t.Errorf("a plain jpeg = %v %v", c.ContentType, err)
	}
}

// A PNG header that claims a picture far larger than is allowed is refused before any pixel is allocated.
func TestCleanRefusesADecompressionBomb(t *testing.T) {
	ihdr := binary.BigEndian.AppendUint32(nil, 60000)
	ihdr = binary.BigEndian.AppendUint32(ihdr, 60000)
	ihdr = append(ihdr, 8, 6, 0, 0, 0)
	body := append([]byte("IHDR"), ihdr...)
	b := append([]byte("\x89PNG\r\n\x1a\n"), binary.BigEndian.AppendUint32(nil, uint32(len(ihdr)))...)
	b = append(b, body...)
	b = binary.BigEndian.AppendUint32(b, crc32.ChecksumIEEE(body))
	if _, err := clean(b); err == nil {
		t.Error("a 3.6 gigapixel PNG was accepted")
	}
}
