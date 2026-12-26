package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// ppmToPNG converts a binary PPM (P6) image, which is what libvirt's QEMU
// screenshot API returns, into PNG so browsers can display it directly.
func ppmToPNG(data []byte) ([]byte, error) {
	if !bytes.HasPrefix(data, []byte("P6")) {
		return nil, errors.New("unsupported image format (expected P6 PPM)")
	}
	pos := 2
	nextToken := func() (string, error) {
		for pos < len(data) {
			c := data[pos]
			if c == '#' {
				for pos < len(data) && data[pos] != '\n' {
					pos++
				}
				continue
			}
			if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
				pos++
				continue
			}
			break
		}
		start := pos
		for pos < len(data) && !bytes.ContainsRune([]byte(" \t\r\n"), rune(data[pos])) {
			pos++
		}
		if start == pos {
			return "", errors.New("unexpected end of PPM header")
		}
		return string(data[start:pos]), nil
	}
	wTok, err := nextToken()
	if err != nil {
		return nil, err
	}
	hTok, err := nextToken()
	if err != nil {
		return nil, err
	}
	maxTok, err := nextToken()
	if err != nil {
		return nil, err
	}
	w, err := strconv.Atoi(wTok)
	if err != nil || w <= 0 || w > 16384 {
		return nil, fmt.Errorf("invalid PPM width %q", wTok)
	}
	h, err := strconv.Atoi(hTok)
	if err != nil || h <= 0 || h > 16384 {
		return nil, fmt.Errorf("invalid PPM height %q", hTok)
	}
	maxVal, err := strconv.Atoi(maxTok)
	if err != nil || maxVal <= 0 || maxVal > 65535 {
		return nil, fmt.Errorf("invalid PPM maxval %q", maxTok)
	}
	// Exactly one whitespace byte separates the header from the raster.
	if pos >= len(data) {
		return nil, errors.New("truncated PPM data")
	}
	if data[pos] == '\r' && pos+1 < len(data) && data[pos+1] == '\n' {
		pos += 2
	} else {
		pos++
	}
	bpp := 3
	if maxVal > 255 {
		bpp = 6
	}
	need := w * h * bpp
	if len(data)-pos < need {
		return nil, errors.New("truncated PPM pixel data")
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	p := pos
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var r, g, b uint8
			if bpp == 3 {
				r, g, b = data[p], data[p+1], data[p+2]
				p += 3
			} else {
				r = uint8((int(data[p])<<8 | int(data[p+1])) * 255 / maxVal)
				g = uint8((int(data[p+2])<<8 | int(data[p+3])) * 255 / maxVal)
				b = uint8((int(data[p+4])<<8 | int(data[p+5])) * 255 / maxVal)
				p += 6
			}
			img.SetRGBA(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// screenshotViaVirsh asks libvirt (via virsh) for a console screenshot and
// converts the returned PPM/RGB data to PNG.
func (s *VMService) screenshotViaVirsh(depthDomain string) ([]byte, string, error) {
	tmp, err := os.CreateTemp(s.app.Cfg.TempDir(), "screenshot-*")
	if err != nil {
		return nil, "", err
	}
	path := tmp.Name()
	_ = tmp.Close()
	_ = os.Remove(path)
	defer os.Remove(path)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.app.Cfg.Virsh, "screenshot", depthDomain, path)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, "", fmt.Errorf("virsh screenshot 失败: %v: %s", err, strings.TrimSpace(string(out)))
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, "", fmt.Errorf("读取截图文件失败: %w", err)
	}
	if len(data) == 0 {
		return nil, "", errors.New("截图内容为空")
	}
	if bytes.HasPrefix(data, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		return data, "image/png", nil
	}
	pngData, err := ppmToPNG(data)
	if err != nil {
		return nil, "", fmt.Errorf("转换截图为 PNG 失败: %w", err)
	}
	return pngData, "image/png", nil
}
