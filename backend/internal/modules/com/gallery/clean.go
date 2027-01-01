package gallery

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
)

// Limits of the re-encode step.
const (
	maxPixels    = 40_000_000 // refuses decompression bombs before the image is decoded
	maxCleanSize = 25 << 20   // a clean copy larger than this is refused
	thumbEdge    = 480        // the long edge of a thumbnail
	jpegQuality  = 90
	thumbQuality = 80
)

var errUndecodable = errors.New("gallery: the file is not a JPEG or PNG image that can be decoded")

// cleaned is a photo re-encoded from its pixels: no EXIF (location, camera, time), no ICC profile, no text chunks, no
// appended data. Thumb is a small JPEG of it.
type cleaned struct {
	Data, Thumb []byte
	ContentType string
}

// clean decodes a JPEG or PNG, applies the EXIF orientation (so the photo stays upright once the tag is gone) and
// writes a new file from the pixels alone. Anything that does not decode is refused. WebP cannot be decoded with the
// libraries this project has, so it is refused too.
func clean(data []byte) (cleaned, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "jpeg" && format != "png") || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > maxPixels {
		return cleaned{}, errUndecodable
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return cleaned{}, errUndecodable
	}
	if format == "jpeg" {
		img = orient(img, exifOrientation(data))
	}
	var buf bytes.Buffer
	out := cleaned{ContentType: "image/" + format}
	if format == "jpeg" {
		err = jpeg.Encode(&buf, img, &jpeg.Options{Quality: jpegQuality})
	} else {
		err = (&png.Encoder{CompressionLevel: png.DefaultCompression}).Encode(&buf, img)
	}
	if err != nil || buf.Len() > maxCleanSize {
		return cleaned{}, errUndecodable
	}
	out.Data = buf.Bytes()
	var tb bytes.Buffer
	if err := jpeg.Encode(&tb, thumbnail(img), &jpeg.Options{Quality: thumbQuality}); err != nil {
		return cleaned{}, errUndecodable
	}
	out.Thumb = tb.Bytes()
	return out, nil
}

// exifOrientation returns the EXIF orientation (1 to 8) of a JPEG, or 1 when there is none.
func exifOrientation(b []byte) int {
	if len(b) < 4 || b[0] != 0xFF || b[1] != 0xD8 {
		return 1
	}
	for i := 2; i+4 <= len(b); {
		if b[i] != 0xFF {
			return 1
		}
		marker, n := b[i+1], int(binary.BigEndian.Uint16(b[i+2:i+4]))
		if marker == 0xDA || marker == 0xD9 || n < 2 || i+2+n > len(b) {
			return 1
		}
		if seg := b[i+4 : i+2+n]; marker == 0xE1 && bytes.HasPrefix(seg, []byte("Exif\x00\x00")) {
			return tiffOrientation(seg[6:])
		}
		i += 2 + n
	}
	return 1
}

func tiffOrientation(t []byte) int {
	if len(t) < 8 {
		return 1
	}
	var bo binary.ByteOrder
	switch string(t[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return 1
	}
	off := int(bo.Uint32(t[4:8]))
	if off < 8 || off+2 > len(t) {
		return 1
	}
	count := int(bo.Uint16(t[off : off+2]))
	for i := 0; i < count; i++ {
		e := off + 2 + i*12
		if e+12 > len(t) {
			return 1
		}
		if bo.Uint16(t[e:e+2]) == 0x0112 {
			if v := int(bo.Uint16(t[e+8 : e+10])); v >= 1 && v <= 8 {
				return v
			}
			return 1
		}
	}
	return 1
}

// orient returns the image turned upright for an EXIF orientation value.
func orient(src image.Image, o int) image.Image {
	if o <= 1 || o > 8 {
		return src
	}
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	dw, dh := sw, sh
	if o >= 5 {
		dw, dh = sh, sw
	}
	dst := image.NewNRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < sh; y++ {
		for x := 0; x < sw; x++ {
			var dx, dy int
			switch o {
			case 2:
				dx, dy = sw-1-x, y
			case 3:
				dx, dy = sw-1-x, sh-1-y
			case 4:
				dx, dy = x, sh-1-y
			case 5:
				dx, dy = y, x
			case 6:
				dx, dy = sh-1-y, x
			case 7:
				dx, dy = sh-1-y, sw-1-x
			case 8:
				dx, dy = y, sw-1-x
			}
			dst.Set(dx, dy, src.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	return dst
}

// thumbnail shrinks the image to at most thumbEdge on its long edge, averaging a few samples for each new pixel, on a
// white background (a thumbnail is a JPEG, which has no transparency).
func thumbnail(src image.Image) image.Image {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	dw, dh := sw, sh
	if long := max(sw, sh); long > thumbEdge {
		dw, dh = max(1, sw*thumbEdge/long), max(1, sh*thumbEdge/long)
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	k := max(1, min(4, sw/dw)) // samples a side inside each block
	for y := 0; y < dh; y++ {
		for x := 0; x < dw; x++ {
			var r, g, bl, n uint32
			for j := 0; j < k; j++ {
				for i := 0; i < k; i++ {
					sx := b.Min.X + (x*sw+(2*i+1)*sw/(2*k))/dw
					sy := b.Min.Y + (y*sh+(2*j+1)*sh/(2*k))/dh
					c := color.NRGBAModel.Convert(src.At(min(sx, b.Max.X-1), min(sy, b.Max.Y-1))).(color.NRGBA)
					// composite over white
					a := uint32(c.A)
					r += (uint32(c.R)*a + 255*(255-a)) / 255
					g += (uint32(c.G)*a + 255*(255-a)) / 255
					bl += (uint32(c.B)*a + 255*(255-a)) / 255
					n++
				}
			}
			dst.SetRGBA(x, y, color.RGBA{uint8(r / n), uint8(g / n), uint8(bl / n), 255})
		}
	}
	return dst
}
