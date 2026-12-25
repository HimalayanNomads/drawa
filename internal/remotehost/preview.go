package remotehost

import (
	"bytes"
	"context"
	"encoding/base64"
	"image/png"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"drawa/internal/sysx"
)

func validPreview(value string) bool {
	if len(value) > 2048 {
		return false
	}
	u, err := url.Parse(value)
	if err != nil || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	if !strings.EqualFold(u.Hostname(), "localhost") && !net.ParseIP(u.Hostname()).IsLoopback() {
		return false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		return err == nil && n > 0
	}
	return true
}

const maxScreenshot = 8 << 20

func (h *Host) capturePreview(preview string) (screenshot, message string) {
	if h.browser == "" {
		return "", "The turn finished. Configure a Chromium browser on the host to capture previews."
	}
	const fail = "The turn finished. The host could not capture the preview."
	dir, err := os.MkdirTemp(h.dir, ".preview-*")
	if err != nil {
		return "", fail
	}
	defer os.RemoveAll(dir)
	path, err := filepath.Abs(filepath.Join(dir, "preview.png"))
	if err != nil {
		return "", fail
	}
	ctx, cancel := context.WithTimeout(h.ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, h.browser,
		"--headless", "--disable-gpu", "--disable-background-networking", "--no-first-run",
		"--user-data-dir="+filepath.Join(filepath.Dir(path), "profile"), "--window-size=1280,900",
		// Chromium's implicit loopback bypass keeps local requests direct and routes other traffic to a closed port.
		"--proxy-server=http://127.0.0.1:1", "--screenshot="+path, preview,
	)
	cmd.Dir = h.root
	group := sysx.NewGroup(cmd)
	defer group.Release()
	cmd.Cancel = group.Kill
	if err := group.Start(); err != nil {
		return "", fail
	}
	if err := cmd.Wait(); err != nil {
		return "", fail
	}
	file, err := os.Open(path)
	if err != nil {
		return "", fail
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxScreenshot+1))
	if err != nil || len(data) > maxScreenshot {
		return "", fail
	}
	image, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || image.Width <= 0 || image.Height <= 0 || image.Width > 4096 || image.Height > 4096 {
		return "", fail
	}
	return base64.StdEncoding.EncodeToString(data), ""
}
