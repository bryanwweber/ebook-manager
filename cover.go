package main

import (
	"bytes"
	"context"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"net/http"
	"sync"

	"github.com/bryanwweber/ebook-manager/internal/library"
	"golang.org/x/image/draw"
)

// A page can request 25 covers at once. Decode one full image at a time,
// then let the browser cache only the small rendition.
func coverHandler(db *library.DB) http.HandlerFunc {
	var decode sync.Mutex
	return func(w http.ResponseWriter, r *http.Request) {
		decode.Lock()
		thumb, err := coverThumbnail(r.Context(), db, r.PathValue("id"))
		decode.Unlock()
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "private, max-age=3600")
		_, _ = w.Write(thumb) // #nosec G705 -- png.Encode generates the entire image/png response.
	}
}

func coverThumbnail(ctx context.Context, db *library.DB, id string) ([]byte, error) {
	f, err := db.OpenCover(ctx, id)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 16_000_000/cfg.Height {
		return nil, errors.New("invalid or oversized cover")
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	src, _, err := image.Decode(f)
	if err != nil {
		return nil, err
	}
	scale := min(1.0, 192.0/float64(cfg.Width), 288.0/float64(cfg.Height))
	dst := image.NewRGBA(image.Rect(0, 0, max(1, int(float64(cfg.Width)*scale)), max(1, int(float64(cfg.Height)*scale))))
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
	var data bytes.Buffer
	err = png.Encode(&data, dst)
	return data.Bytes(), err
}
