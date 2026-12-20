package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	maxImageURLLength = 8192
	maxImageBytes     = 20 << 20
	maxImagePixels    = 20_000_000
	thumbnailMaxSide  = 320
	imageCacheMaxSize = 512 << 20
	imageCacheMaxAge  = 30 * 24 * time.Hour
)

type imageCall struct {
	done chan struct{}
	path string
	err  error
}

type imageCacheFile struct {
	path    string
	size    int64
	modTime time.Time
}

func (s *Server) handleImageThumbnail(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		methodNotAllowed(w)
		return
	}
	rawURL := strings.TrimSpace(r.URL.Query().Get("url"))
	if len(rawURL) == 0 || len(rawURL) > maxImageURLLength {
		http.Error(w, "invalid image URL", http.StatusBadRequest)
		return
	}
	parsed, err := validateImageURL(rawURL)
	if err != nil {
		http.Error(w, "invalid image URL", http.StatusBadRequest)
		return
	}
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(parsed.String())))
	path, err := s.getCachedImage(r.Context(), key, parsed)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			status = http.StatusGatewayTimeout
		}
		http.Error(w, "image unavailable", status)
		return
	}
	serveCachedImage(w, r, path)
}

func validateImageURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return nil, errors.New("only public HTTP(S) image URLs are allowed")
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return nil, errors.New("local hosts are not allowed")
	}
	port := u.Port()
	if port != "" && !((u.Scheme == "http" && port == "80") || (u.Scheme == "https" && port == "443")) {
		return nil, errors.New("non-standard ports are not allowed")
	}
	if ip := net.ParseIP(host); ip != nil && !isPublicImageIP(ip) {
		return nil, errors.New("private IP addresses are not allowed")
	}
	u.Fragment = ""
	return u, nil
}

func isPublicImageIP(ip net.IP) bool {
	ip = ip.To16()
	if ip == nil {
		return false
	}
	if ipv4 := ip.To4(); ipv4 != nil {
		ip = ipv4
	}
	if ip.IsUnspecified() || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || !ip.IsGlobalUnicast() {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		blocked := []string{
			"0.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16",
			"192.0.0.0/24", "192.0.2.0/24",
			"198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4",
		}
		for _, cidr := range blocked {
			_, network, _ := net.ParseCIDR(cidr)
			if network.Contains(v4) {
				return false
			}
		}
		return true
	}
	blocked := []string{"64:ff9b::/96", "100::/64", "2001:db8::/32"}
	for _, cidr := range blocked {
		_, network, _ := net.ParseCIDR(cidr)
		if network.Contains(ip) {
			return false
		}
	}
	return true
}

func (s *Server) getCachedImage(ctx context.Context, key string, source *url.URL) (string, error) {
	cacheDir := filepath.Join(s.workDir, "image-cache")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return "", err
	}
	cachePath := filepath.Join(cacheDir, key+".img")
	if info, err := os.Stat(cachePath); err == nil {
		if time.Since(info.ModTime()) <= imageCacheMaxAge {
			return cachePath, nil
		}
		_ = os.Remove(cachePath)
	}

	s.imageMu.Lock()
	if s.imageCalls == nil {
		s.imageCalls = make(map[string]*imageCall)
	}
	if current := s.imageCalls[key]; current != nil {
		s.imageMu.Unlock()
		select {
		case <-current.done:
			return current.path, current.err
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	current := &imageCall{done: make(chan struct{})}
	s.imageCalls[key] = current
	s.imageMu.Unlock()

	data, err := s.downloadImage(ctx, source)
	if err == nil {
		var cached []byte
		cached, err = makeImageThumbnail(data)
		if err == nil {
			err = writeImageCache(cachePath, cached)
		}
	}
	if err == nil {
		current.path = cachePath
		s.pruneImageCache(cacheDir)
	}
	current.err = err

	s.imageMu.Lock()
	delete(s.imageCalls, key)
	close(current.done)
	s.imageMu.Unlock()
	return current.path, current.err
}

func (s *Server) downloadImage(ctx context.Context, source *url.URL) ([]byte, error) {
	s.imageMu.Lock()
	if s.imageSlots == nil {
		s.imageSlots = make(chan struct{}, 3)
	}
	slots := s.imageSlots
	s.imageMu.Unlock()
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	transport := &http.Transport{
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          8,
		MaxIdleConnsPerHost:   2,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   8 * time.Second,
		ResponseHeaderTimeout: 12 * time.Second,
		DialContext:           safeImageDialContext,
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   18 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many image redirects")
			}
			if _, err := validateImageURL(req.URL.String()); err != nil {
				return err
			}
			return nil
		},
	}
	defer transport.CloseIdleConnections()

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, source.String(), nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "image/avif,image/webp,image/apng,image/svg+xml,image/*;q=0.9,*/*;q=0.5")
	request.Header.Set("User-Agent", "SaytVigruzka/1.0 image-thumbnail")
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("image server returned %s", response.Status)
	}
	if response.ContentLength > maxImageBytes {
		return nil, errors.New("image is too large")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxImageBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || len(data) > maxImageBytes {
		return nil, errors.New("image is empty or too large")
	}
	if detectImageType(data) == "" {
		return nil, errors.New("response is not a supported image")
	}
	return data, nil
}

func safeImageDialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	if port != "80" && port != "443" {
		return nil, errors.New("non-standard image port is not allowed")
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}
	var lastErr error
	for _, resolved := range ips {
		if !isPublicImageIP(resolved.IP) {
			continue
		}
		conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(resolved.IP.String(), port))
		if dialErr == nil {
			return conn, nil
		}
		lastErr = dialErr
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errors.New("image host does not resolve to a public IP address")
}

func makeImageThumbnail(data []byte) ([]byte, error) {
	kind := detectImageType(data)
	if kind == "" {
		return nil, errors.New("not an image")
	}
	if kind == "image/gif" || kind == "image/webp" || kind == "image/avif" || kind == "image/bmp" {
		return data, nil
	}
	decodedConfig, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || decodedConfig.Width <= 0 || decodedConfig.Height <= 0 || int64(decodedConfig.Width)*int64(decodedConfig.Height) > maxImagePixels {
		// Keep browser-supported formats that Go's standard library cannot decode
		// (notably WebP/AVIF) cached locally instead of making them fail entirely.
		return data, nil
	}
	decoded, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return data, nil
	}
	bounds := decoded.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	scale := math.Min(1, float64(thumbnailMaxSide)/float64(max(width, height)))
	targetWidth := max(1, int(math.Round(float64(width)*scale)))
	targetHeight := max(1, int(math.Round(float64(height)*scale)))
	resized := resizeBilinear(decoded, targetWidth, targetHeight)
	background := image.NewRGBA(resized.Bounds())
	draw.Draw(background, background.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.Draw(background, background.Bounds(), resized, resized.Bounds().Min, draw.Over)
	var output bytes.Buffer
	if err := jpeg.Encode(&output, background, &jpeg.Options{Quality: 82}); err != nil {
		return nil, err
	}
	return output.Bytes(), nil
}

func resizeBilinear(source image.Image, width, height int) *image.RGBA {
	bounds := source.Bounds()
	output := image.NewRGBA(image.Rect(0, 0, width, height))
	if width == 0 || height == 0 {
		return output
	}
	xScale := float64(bounds.Dx()) / float64(width)
	yScale := float64(bounds.Dy()) / float64(height)
	for y := 0; y < height; y++ {
		sourceY := float64(bounds.Min.Y) + (float64(y)+0.5)*yScale - 0.5
		y0 := int(math.Floor(sourceY))
		y1 := y0 + 1
		fy := sourceY - float64(y0)
		if y0 < bounds.Min.Y {
			y0, fy = bounds.Min.Y, 0
		}
		if y1 >= bounds.Max.Y {
			y1 = bounds.Max.Y - 1
		}
		for x := 0; x < width; x++ {
			sourceX := float64(bounds.Min.X) + (float64(x)+0.5)*xScale - 0.5
			x0 := int(math.Floor(sourceX))
			x1 := x0 + 1
			fx := sourceX - float64(x0)
			if x0 < bounds.Min.X {
				x0, fx = bounds.Min.X, 0
			}
			if x1 >= bounds.Max.X {
				x1 = bounds.Max.X - 1
			}
			c00 := colorToFloat(source.At(x0, y0))
			c10 := colorToFloat(source.At(x1, y0))
			c01 := colorToFloat(source.At(x0, y1))
			c11 := colorToFloat(source.At(x1, y1))
			var values [4]float64
			for channel := range values {
				top := c00[channel]*(1-fx) + c10[channel]*fx
				bottom := c01[channel]*(1-fx) + c11[channel]*fx
				values[channel] = top*(1-fy) + bottom*fy
			}
			output.SetRGBA(x, y, color.RGBA{
				R: uint8(clampFloat(values[0] / 257)),
				G: uint8(clampFloat(values[1] / 257)),
				B: uint8(clampFloat(values[2] / 257)),
				A: uint8(clampFloat(values[3] / 257)),
			})
		}
	}
	return output
}

func colorToFloat(value color.Color) [4]float64 {
	r, g, b, a := value.RGBA()
	return [4]float64{float64(r), float64(g), float64(b), float64(a)}
}

func clampFloat(value float64) float64 {
	if value < 0 {
		return 0
	}
	if value > 255 {
		return 255
	}
	return math.Round(value)
}

func detectImageType(data []byte) string {
	if len(data) < 12 {
		return ""
	}
	if bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")) {
		return "image/png"
	}
	if bytes.HasPrefix(data, []byte("\xff\xd8\xff")) {
		return "image/jpeg"
	}
	if bytes.HasPrefix(data, []byte("GIF87a")) || bytes.HasPrefix(data, []byte("GIF89a")) {
		return "image/gif"
	}
	if string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		return "image/webp"
	}
	if string(data[:2]) == "BM" {
		return "image/bmp"
	}
	if string(data[4:8]) == "ftyp" && (bytes.Contains(data[:32], []byte("avif")) || bytes.Contains(data[:32], []byte("avis"))) {
		return "image/avif"
	}
	return ""
}

func writeImageCache(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func (s *Server) pruneImageCache(cacheDir string) {
	s.imageMu.Lock()
	defer s.imageMu.Unlock()
	if time.Since(s.imageCacheLastPrune) < 10*time.Minute {
		return
	}
	s.imageCacheLastPrune = time.Now()
	files, err := os.ReadDir(cacheDir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-imageCacheMaxAge)
	entries := make([]imageCacheFile, 0, len(files))
	var total int64
	for _, entry := range files {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".img") {
			continue
		}
		path := filepath.Join(cacheDir, entry.Name())
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			_ = os.Remove(path)
			continue
		}
		entries = append(entries, imageCacheFile{path: path, size: info.Size(), modTime: info.ModTime()})
		total += info.Size()
	}
	if total <= imageCacheMaxSize {
		return
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].modTime.Before(entries[j].modTime) })
	for _, entry := range entries {
		if total <= imageCacheMaxSize {
			break
		}
		if err := os.Remove(entry.path); err == nil {
			total -= entry.size
		}
	}
}

func serveCachedImage(w http.ResponseWriter, r *http.Request, path string) {
	file, err := os.Open(path)
	if err != nil {
		http.Error(w, "image unavailable", http.StatusNotFound)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		http.Error(w, "image unavailable", http.StatusNotFound)
		return
	}
	header := make([]byte, 32)
	n, _ := file.Read(header)
	contentType := detectImageType(header[:n])
	if contentType == "" {
		http.Error(w, "invalid cached image", http.StatusUnsupportedMediaType)
		return
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		http.Error(w, "image unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "private, max-age=86400, stale-while-revalidate=604800")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", "inline")
	http.ServeContent(w, r, "thumbnail", info.ModTime(), file)
}
