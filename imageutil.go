package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	_ "image/png"
	"os"
	"strings"

	"golang.org/x/image/draw"
)

// photoInfo is what we learn from a photo file without any AI.
type photoInfo struct {
	W, H        int    // as displayed (after EXIF rotation)
	Orientation int    // EXIF orientation, 1 = normal
	Date        string // YYYYMMDD from EXIF DateTimeOriginal, "" if unknown
	Format      string // "jpeg" or "png"
}

// loadPhoto decodes a JPEG/PNG. The image is NOT rotated yet (rotating 24 megapixels is slow);
// use scaled() to get a small, correctly rotated copy. W/H are as displayed.
func loadPhoto(path string) (image.Image, photoInfo, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, photoInfo{}, err
	}
	img, format, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, photoInfo{}, err
	}
	info := photoInfo{Orientation: 1, Format: format}
	if format == "jpeg" {
		info.Orientation, info.Date = readExif(b)
	}
	info.W, info.H = img.Bounds().Dx(), img.Bounds().Dy()
	if info.Orientation >= 5 && info.Orientation <= 8 {
		info.W, info.H = info.H, info.W
	}
	return img, info, nil
}

// scaled returns a copy at most edge pixels on its longest side, rotated the way it's displayed.
func scaled(img image.Image, info photoInfo, edge int) image.Image {
	return orient(fit(img, edge), info.Orientation)
}

// fit scales img down so its longest side is at most edge pixels.
func fit(img image.Image, edge int) image.Image {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	if w <= edge && h <= edge {
		return img
	}
	nw, nh := edge, h*edge/w
	if h > w {
		nw, nh = w*edge/h, edge
	}
	// a cheap halving pass first keeps CatmullRom fast on 24-megapixel photos
	for w >= nw*4 && h >= nh*4 {
		w, h = w/2, h/2
		half := image.NewRGBA(image.Rect(0, 0, w, h))
		draw.ApproxBiLinear.Scale(half, half.Bounds(), img, img.Bounds(), draw.Src, nil)
		img = half
	}
	dst := image.NewRGBA(image.Rect(0, 0, max(nw, 1), max(nh, 1)))
	draw.CatmullRom.Scale(dst, dst.Bounds(), img, img.Bounds(), draw.Src, nil)
	return dst
}

// flatten puts the picture on white (JPEG has no transparency; PNG logos would turn black).
func flatten(img image.Image) image.Image {
	if o, ok := img.(interface{ Opaque() bool }); ok && o.Opaque() {
		return img
	}
	dst := image.NewRGBA(img.Bounds())
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.Draw(dst, dst.Bounds(), img, img.Bounds().Min, draw.Over)
	return dst
}

func saveJPEG(img image.Image, path string, quality int) error {
	img = flatten(img)
	tmp := path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	err = jpeg.Encode(f, img, &jpeg.Options{Quality: quality})
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

func encodeJPEG(img image.Image, quality int) ([]byte, error) {
	img = flatten(img)
	var buf bytes.Buffer
	err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality})
	return buf.Bytes(), err
}

// dhash is a 64-bit "difference hash": similar pictures (resized, recompressed) get hashes a few
// bits apart. Same idea as the delivery build; values are close, not identical, to PIL's.
func dhash(img image.Image) uint64 {
	small := image.NewGray(image.Rect(0, 0, 9, 8))
	src := fit(img, 160)
	draw.BiLinear.Scale(small, small.Bounds(), src, src.Bounds(), draw.Src, nil)
	var bits uint64
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			bits <<= 1
			if small.GrayAt(x, y).Y > small.GrayAt(x+1, y).Y {
				bits |= 1
			}
		}
	}
	return bits
}

func hamming(a, b uint64) int {
	n := 0
	for x := a ^ b; x != 0; x &= x - 1 {
		n++
	}
	return n
}

// orient applies an EXIF orientation (1-8).
func orient(img image.Image, o int) image.Image {
	if o <= 1 || o > 8 {
		return img
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	swap := o >= 5
	dw, dh := w, h
	if swap {
		dw, dh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var dx, dy int
			switch o {
			case 2:
				dx, dy = w-1-x, y
			case 3:
				dx, dy = w-1-x, h-1-y
			case 4:
				dx, dy = x, h-1-y
			case 5:
				dx, dy = y, x
			case 6:
				dx, dy = h-1-y, x
			case 7:
				dx, dy = h-1-y, w-1-x
			case 8:
				dx, dy = y, w-1-x
			}
			dst.Set(dx, dy, color.RGBAModel.Convert(img.At(b.Min.X+x, b.Min.Y+y)))
		}
	}
	return dst
}

// readExif pulls Orientation (0x0112) and DateTimeOriginal (0x9003) out of a JPEG's EXIF block.
func readExif(b []byte) (orientation int, date string) {
	orientation = 1
	if len(b) < 4 || b[0] != 0xFF || b[1] != 0xD8 {
		return
	}
	i := 2
	for i+4 <= len(b) {
		if b[i] != 0xFF {
			return
		}
		marker := b[i+1]
		size := int(binary.BigEndian.Uint16(b[i+2:]))
		if marker == 0xDA || size < 2 || i+2+size > len(b) {
			return
		}
		seg := b[i+4 : i+2+size]
		if marker == 0xE1 && len(seg) > 14 && string(seg[:6]) == "Exif\x00\x00" {
			return parseTiff(seg[6:])
		}
		i += 2 + size
	}
	return
}

func parseTiff(t []byte) (orientation int, date string) {
	orientation = 1
	if len(t) < 8 {
		return
	}
	var bo binary.ByteOrder
	switch string(t[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return
	}
	readIFD := func(off uint32, fn func(tag uint16, typ uint16, count uint32, val []byte)) {
		if int(off)+2 > len(t) {
			return
		}
		n := int(bo.Uint16(t[off:]))
		for k := 0; k < n; k++ {
			e := int(off) + 2 + k*12
			if e+12 > len(t) {
				return
			}
			fn(bo.Uint16(t[e:]), bo.Uint16(t[e+2:]), bo.Uint32(t[e+4:]), t[e+8:e+12])
		}
	}
	var exifOff uint32
	readIFD(bo.Uint32(t[4:]), func(tag, typ uint16, count uint32, val []byte) {
		switch tag {
		case 0x0112:
			orientation = int(bo.Uint16(val))
		case 0x8769:
			exifOff = bo.Uint32(val)
		}
	})
	if exifOff > 0 {
		readIFD(exifOff, func(tag, typ uint16, count uint32, val []byte) {
			if tag == 0x9003 && count >= 10 {
				off := bo.Uint32(val)
				if int(off)+10 <= len(t) {
					s := string(t[off : off+10]) // "2024:05:17"
					s = strings.ReplaceAll(s, ":", "")
					if len(s) == 8 && s[0] >= '1' && s[0] <= '2' {
						date = s
					}
				}
			}
		})
	}
	return
}
