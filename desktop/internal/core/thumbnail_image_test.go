package core

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
)

func TestPortableThumbnailLimits(t *testing.T) {
	dir := t.TempDir()
	f, err := os.Create(filepath.Join(dir, "phone.jpg"))
	must(t, err)
	defer f.Close()
	must(t, jpeg.Encode(f, image.NewGray(image.Rect(0, 0, 4032, 3024)), nil))
	d := thumbnailDecoder{}
	src := thumbnailSource{f, "jpg"}
	if got := d.extract(t.Context(), src); got.status != mediaOK || got.width != 4032 || got.height != 3024 || got.w != 320 || got.h != 240 {
		t.Errorf("12 MP photo: status %d, dimensions %v, output %dx%d", got.status, got.mediaInfo, got.w, got.h)
	}
	must(t, f.Truncate(32<<20))
	root, err := os.OpenRoot(dir)
	must(t, err)
	defer root.Close()
	checkSource := func(want byte) {
		t.Helper()
		info, err := f.Stat()
		must(t, err)
		opened, status := (folderEntry{info: info}).mediaSource(root, mediaThumb)
		if opened.file != nil {
			defer opened.file.Close()
			status = d.extract(t.Context(), opened).status
		}
		if status != want {
			t.Errorf("%d bytes: status %d, want %d", info.Size(), status, want)
		}
	}
	checkSource(mediaOK)
	if got := d.extract(t.Context(), thumbnailSource{f, "png"}); got.status != mediaDecodeFailed {
		t.Errorf("JPEG under PNG extension: status %d", got.status)
	}
	must(t, f.Truncate(32<<20+1))
	checkSource(mediaTooLarge)
	if got := d.extract(t.Context(), src); got.status != mediaTooLarge {
		t.Error("accepted an oversized file")
	}
}

func TestPortableThumbnailRejectsOversizedConfig(t *testing.T) {
	var b bytes.Buffer
	must(t, jpeg.Encode(&b, image.NewGray(image.Rect(0, 0, 8, 8)), nil))
	data := b.Bytes()
	sof := bytes.Index(data, []byte{0xff, 0xc0})
	if sof < 0 {
		t.Fatal("missing baseline JPEG frame header")
	}
	for _, size := range [][2]uint16{{6001, 6000}, {16385, 1}} {
		binary.BigEndian.PutUint16(data[sof+5:], size[1])
		binary.BigEndian.PutUint16(data[sof+7:], size[0])
		f, err := os.CreateTemp(t.TempDir(), "*.jpg")
		must(t, err)
		_, err = f.Write(data)
		must(t, err)
		d := thumbnailDecoder{}
		got := d.extract(t.Context(), thumbnailSource{f, "jpg"})
		must(t, f.Close())
		if got.status != mediaTooLarge || got.width != 0 || len(got.jpeg) != 0 {
			t.Fatalf("did not reject %v before decode: status %d", size, got.status)
		}
	}
}

func TestPortableThumbnailOrientation(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 640, 320))
	for y := range 320 {
		for x := range 640 {
			img.SetGray(x, y, color.Gray{Y: uint8(32 + 64*(x/320+2*(y/160)))})
		}
	}
	var b bytes.Buffer
	must(t, jpeg.Encode(&b, img, nil))
	// The digits identify the four input quadrants in reading order.
	for orientation, want := range []string{"1234", "1234", "2143", "4321", "3412", "1324", "3142", "4231", "2413", "1234"} {
		var order binary.AppendByteOrder = binary.LittleEndian
		tiff := []byte("II")
		if orientation%2 == 0 {
			order, tiff = binary.BigEndian, []byte("MM")
		}
		tiff = order.AppendUint16(tiff, 42)
		tiff = order.AppendUint32(tiff, 8)
		for _, v := range []uint16{1, 0x0112, 3} {
			tiff = order.AppendUint16(tiff, v)
		}
		tiff = order.AppendUint32(tiff, 1)
		tiff = order.AppendUint16(tiff, uint16(orientation))
		tiff = append(tiff, make([]byte, 6)...)
		data := []byte("\xff\xd8\xff\xe1\x00\x05XMP\xff\xfe\x00\x10PRIVATE_ARTIST\xff\xe1")
		data = binary.BigEndian.AppendUint16(data, uint16(8+len(tiff)))
		data = append(data, "Exif\x00\x00"...)
		data = append(data, tiff...)
		data = append(data, b.Bytes()[2:]...)
		f, err := os.CreateTemp(t.TempDir(), "*.jpeg")
		must(t, err)
		_, err = f.Write(data)
		must(t, err)
		d := thumbnailDecoder{}
		got := d.extract(t.Context(), thumbnailSource{f, "jpeg"})
		must(t, f.Close())
		w, h := 320, 160
		if orientation >= 5 && orientation <= 8 {
			w, h = h, w
		}
		if got.status != mediaOK || int(got.width) != 2*w || int(got.height) != 2*h || int(got.w) != w || int(got.h) != h || bytes.Contains(got.jpeg, []byte("Exif")) {
			t.Errorf("orientation %d: status %d, source %v, output %dx%d", orientation, got.status, got.mediaInfo, got.w, got.h)
			continue
		}
		checkPhoto(t, got.jpeg, w, h)
		out, err := jpeg.Decode(bytes.NewReader(got.jpeg))
		must(t, err)
		for i, q := range want {
			c := out.At(w/4+i%2*w/2, h/4+i/2*h/2)
			if y := color.GrayModel.Convert(c).(color.Gray).Y; y/64 != uint8(q-'1') {
				t.Errorf("orientation %d: quadrant %d luma %d, want input quadrant %c", orientation, i, y, q)
			}
		}
	}
}

func TestScaledThumbnailFiltersOverWhite(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := range 8 {
		for _, x := range []int{3, 4} {
			img.SetRGBA(x, y, color.RGBA{A: 255})
		}
	}
	if c := scaledThumbnail(img, 1).RGBAAt(0, 0); c.A != 255 || c.R < 160 || c.R > 210 {
		t.Fatalf("expected filtered black stripes over white, got %v", c)
	}
}

func TestJPEGOrientationStaysWithinMainIFD(t *testing.T) {
	for _, tiff := range []string{
		"II\x2a\x00\xff\xff\xff\xff\x01\x00",
		"II\x2a\x00\x08\x00\x00\x00\xff\xff",
		"II\x2a\x00\x08\x00\x00\x00\x00\x00\x0e\x00\x00\x00\x01\x00\x12\x01\x03\x00\x01\x00\x00\x00\x06\x00\x00\x00",
	} {
		data := binary.BigEndian.AppendUint16([]byte("\xff\xd8\xff\xe1"), uint16(8+len(tiff)))
		data = append(data, "Exif\x00\x00"+tiff...)
		if got := jpegOrientation(data); got != 1 {
			t.Fatalf("unexpected orientation %d for %x", got, tiff)
		}
	}
}
