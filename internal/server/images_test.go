package server

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"

	"github.com/slchumak75-coder/sayt-vigruzka/internal/config"
)

func TestMakeImageThumbnailResizesPNGToJPEG(t *testing.T) {
	source := image.NewRGBA(image.Rect(0, 0, 640, 320))
	for y := 0; y < source.Bounds().Dy(); y++ {
		for x := 0; x < source.Bounds().Dx(); x++ {
			source.SetRGBA(x, y, color.RGBA{R: 30, G: 140, B: 220, A: 255})
		}
	}
	var input bytes.Buffer
	if err := png.Encode(&input, source); err != nil {
		t.Fatalf("encode test PNG: %v", err)
	}

	thumbnail, err := makeImageThumbnail(input.Bytes())
	if err != nil {
		t.Fatalf("make thumbnail: %v", err)
	}
	if got := detectImageType(thumbnail); got != "image/jpeg" {
		t.Fatalf("thumbnail type = %q, want image/jpeg", got)
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(thumbnail))
	if err != nil {
		t.Fatalf("decode thumbnail config: %v", err)
	}
	if config.Width != thumbnailMaxSide || config.Height != thumbnailMaxSide/2 {
		t.Fatalf("thumbnail dimensions = %dx%d, want %dx%d", config.Width, config.Height, thumbnailMaxSide, thumbnailMaxSide/2)
	}
}

func TestMakeImageThumbnailKeepsBrowserSupportedWebP(t *testing.T) {
	webp := []byte("RIFF\x04\x00\x00\x00WEBP")
	thumbnail, err := makeImageThumbnail(webp)
	if err != nil {
		t.Fatalf("keep WebP image: %v", err)
	}
	if !bytes.Equal(thumbnail, webp) {
		t.Fatal("unsupported-by-Go image format should be retained for browser decoding")
	}
}

func TestValidateImageURLRejectsLocalAndUnsafeTargets(t *testing.T) {
	for _, raw := range []string{
		"file:///etc/passwd",
		"http://localhost/image.jpg",
		"http://127.0.0.1/image.jpg",
		"http://192.168.1.20/image.jpg",
		"https://example.com:444/image.jpg",
		"https://user:password@example.com/image.jpg",
	} {
		if _, err := validateImageURL(raw); err == nil {
			t.Errorf("validateImageURL(%q) unexpectedly succeeded", raw)
		}
	}
	if !isPublicImageIP([]byte{8, 8, 8, 8}) {
		t.Fatal("public DNS IP should be allowed")
	}
	if isPublicImageIP([]byte{169, 254, 169, 254}) {
		t.Fatal("link-local metadata IP must be blocked")
	}
}

func TestImageThumbnailEndpointRejectsInvalidRequests(t *testing.T) {
	srv, err := New(filepath.Join(t.TempDir(), "config.json"), config.DefaultConfig(), "test")
	if err != nil {
		t.Fatalf("create server: %v", err)
	}
	handler := srv.Router()

	post := httptest.NewRecorder()
	handler.ServeHTTP(post, httptest.NewRequest(http.MethodPost, "/api/image-thumbnail", nil))
	if post.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want %d", post.Code, http.StatusMethodNotAllowed)
	}

	requestURL := "/api/image-thumbnail?url=" + url.QueryEscape("http://127.0.0.1/image.png")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, requestURL, nil))
	if response.Code != http.StatusBadRequest {
		t.Fatalf("private image URL status = %d, want %d; body=%s", response.Code, http.StatusBadRequest, response.Body.String())
	}
}

func TestResizeBilinearHandlesNonZeroBounds(t *testing.T) {
	source := image.NewRGBA(image.Rect(5, 7, 15, 17))
	source.SetRGBA(5, 7, color.RGBA{R: 255, A: 255})
	resized := resizeBilinear(source, 5, 5)
	if resized.Bounds() != image.Rect(0, 0, 5, 5) {
		t.Fatalf("resized bounds = %v, want (0,0)-(5,5)", resized.Bounds())
	}
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, resized, nil); err != nil {
		t.Fatalf("encode resized image: %v", err)
	}
}
