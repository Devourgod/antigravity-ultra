package api

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func fileImageETag(absPath string, info os.FileInfo, variant string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%d|%d|%s", absPath, info.Size(), info.ModTime().UnixNano(), variant)))
	return `"` + hex.EncodeToString(sum[:12]) + `"`
}

// serveImageWithOptionalThumb serves an image file directly, or when `?w=<px>` is requested
// generates and disk-caches a lightweight JPEG thumbnail (reducing multi-MB screenshots to ~30KB
// for smooth public-network chat/markdown browsing while clicking opens the original).
func serveImageWithOptionalThumb(w http.ResponseWriter, r *http.Request, absPath, mime, cacheDir string) {
	info, err := os.Stat(absPath)
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}
	isImmutableUpload := strings.HasPrefix(r.URL.Path, "/api/uploads/")
	reqW, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("w")))
	canThumb := reqW > 0 &&
		info.Size() > 4<<10 &&
		(mime == "image/png" || mime == "image/jpeg" || mime == "image/gif")
	if canThumb {
		if reqW < 80 {
			reqW = 80
		}
		if reqW > 1280 {
			reqW = 1280
		}
		if thumbPath, ok := ensureThumbnail(absPath, info, reqW, cacheDir); ok {
			if tf, err := os.Open(thumbPath); err == nil {
				defer tf.Close()
				if tinfo, err := tf.Stat(); err == nil && tinfo.Size() < info.Size() {
					w.Header().Set("Content-Type", "image/jpeg")
					w.Header().Set("ETag", fileImageETag(absPath, info, fmt.Sprintf("w%d", reqW)))
					if isImmutableUpload {
						w.Header().Set("Cache-Control", "private, max-age=604800")
					} else {
						w.Header().Set("Cache-Control", "private, no-cache")
					}
					http.ServeContent(w, r, filepath.Base(thumbPath), info.ModTime(), tf)
					return
				}
			}
		}
	}

	f, err := os.Open(absPath)
	if err != nil {
		http.Error(w, "无法读取文件", http.StatusInternalServerError)
		return
	}
	defer f.Close()
	if mime != "" {
		w.Header().Set("Content-Type", mime)
		if mime == "image/svg+xml" {
			w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
		}
	}
	w.Header().Set("ETag", fileImageETag(absPath, info, "orig"))
	if isImmutableUpload {
		w.Header().Set("Cache-Control", "private, max-age=86400")
	} else {
		w.Header().Set("Cache-Control", "private, no-cache")
	}
	http.ServeContent(w, r, filepath.Base(absPath), info.ModTime(), f)
}

func ensureThumbnail(absPath string, info os.FileInfo, maxW int, cacheDir string) (string, bool) {
	if strings.TrimSpace(cacheDir) == "" {
		cacheDir = os.TempDir()
	}
	thumbsDir := filepath.Join(cacheDir, "thumbs")
	keyRaw := fmt.Sprintf("%s|%d|%d|%d", absPath, info.Size(), info.ModTime().UnixNano(), maxW)
	sum := sha256.Sum256([]byte(keyRaw))
	outPath := filepath.Join(thumbsDir, hex.EncodeToString(sum[:16])+".jpg")
	if st, err := os.Stat(outPath); err == nil && !st.IsDir() && st.Size() > 0 {
		return outPath, true
	}

	f, err := os.Open(absPath)
	if err != nil {
		return "", false
	}
	defer f.Close()
	imgCfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return "", false
	}
	const maxThumbDim = 10000
	const maxThumbPixels = 50_000_000
	if imgCfg.Width <= 0 || imgCfg.Height <= 0 || imgCfg.Width > maxThumbDim || imgCfg.Height > maxThumbDim ||
		int64(imgCfg.Width)*int64(imgCfg.Height) > maxThumbPixels || imgCfg.Width <= maxW {
		return "", false
	}
	if _, err := f.Seek(0, 0); err != nil {
		return "", false
	}
	img, _, err := image.Decode(f)
	if err != nil {
		return "", false
	}
	b := img.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	if srcW <= 0 || srcH <= 0 || srcW <= maxW {
		return "", false
	}
	dstW := maxW
	dstH := int(float64(srcH) * float64(dstW) / float64(srcW))
	if dstH < 1 {
		dstH = 1
	}
	dst := resizeBilinear(img, dstW, dstH)

	if err := os.MkdirAll(thumbsDir, 0o755); err != nil {
		return "", false
	}
	out, err := os.CreateTemp(thumbsDir, "thumb-*.tmp")
	if err != nil {
		return "", false
	}
	tmpPath := out.Name()
	if err := jpeg.Encode(out, dst, &jpeg.Options{Quality: 82}); err != nil {
		_ = out.Close()
		_ = os.Remove(tmpPath)
		return "", false
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", false
	}
	if err := os.Rename(tmpPath, outPath); err != nil {
		_ = os.Remove(tmpPath)
		if st, serr := os.Stat(outPath); serr == nil && st.Size() > 0 {
			return outPath, true
		}
		return "", false
	}
	return outPath, true
}

// resizeBilinear performs fast pure-Go bilinear image downscaling flattened onto a dark canvas.
func resizeBilinear(src image.Image, dstW, dstH int) *image.RGBA {
	sb := src.Bounds()
	srcW, srcH := sb.Dx(), sb.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	xRatio := float64(srcW-1) / float64(maxInt(dstW-1, 1))
	yRatio := float64(srcH-1) / float64(maxInt(dstH-1, 1))
	const bgR, bgG, bgB = 12.0, 15.0, 19.0 // #0c0f13 dark theme matte for transparent PNGs

	for y := 0; y < dstH; y++ {
		sy := yRatio * float64(y)
		y0 := int(sy)
		y1 := y0 + 1
		if y1 >= srcH {
			y1 = srcH - 1
		}
		wy := sy - float64(y0)
		for x := 0; x < dstW; x++ {
			sx := xRatio * float64(x)
			x0 := int(sx)
			x1 := x0 + 1
			if x1 >= srcW {
				x1 = srcW - 1
			}
			wx := sx - float64(x0)

			c00 := color.NRGBAModel.Convert(src.At(sb.Min.X+x0, sb.Min.Y+y0)).(color.NRGBA)
			c10 := color.NRGBAModel.Convert(src.At(sb.Min.X+x1, sb.Min.Y+y0)).(color.NRGBA)
			c01 := color.NRGBAModel.Convert(src.At(sb.Min.X+x0, sb.Min.Y+y1)).(color.NRGBA)
			c11 := color.NRGBAModel.Convert(src.At(sb.Min.X+x1, sb.Min.Y+y1)).(color.NRGBA)

			w00 := (1 - wx) * (1 - wy)
			w10 := wx * (1 - wy)
			w01 := (1 - wx) * wy
			w11 := wx * wy

			a := (float64(c00.A)*w00 + float64(c10.A)*w10 + float64(c01.A)*w01 + float64(c11.A)*w11) / 255.0
			r := float64(c00.R)*w00 + float64(c10.R)*w10 + float64(c01.R)*w01 + float64(c11.R)*w11
			g := float64(c00.G)*w00 + float64(c10.G)*w10 + float64(c01.G)*w01 + float64(c11.G)*w11
			bl := float64(c00.B)*w00 + float64(c10.B)*w10 + float64(c01.B)*w01 + float64(c11.B)*w11

			r = r*a + bgR*(1-a)
			g = g*a + bgG*(1-a)
			bl = bl*a + bgB*(1-a)

			dst.SetRGBA(x, y, color.RGBA{
				R: uint8(clampByte(r)),
				G: uint8(clampByte(g)),
				B: uint8(clampByte(bl)),
				A: 255,
			})
		}
	}
	return dst
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func clampByte(v float64) int {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return int(v + 0.5)
}
