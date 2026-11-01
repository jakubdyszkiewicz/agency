package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func attachmentCommand(ctx context.Context, args []string, out, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("expected attachment upload, list, download or delete")
	}
	action := args[0]
	fs := flags("attachment "+action, stderr)
	base := serverFlag(fs)
	format := outputFlag(fs)
	stage := fs.String("stage", "", "optional stage")
	commit := fs.String("commit", "", "optional commit")
	dest := fs.String("file", "", "download destination")
	if err := parseFlags(fs, args[1:]); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return errors.New("ticket ID is required")
	}
	id, err := strconv.ParseInt(fs.Arg(0), 10, 64)
	if err != nil || id <= 0 {
		return errors.New("ticket ID must be a positive integer")
	}
	u, err := url.Parse(*base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("invalid server URL")
	}
	path := fmt.Sprintf("%s/api/tickets/%d/attachments", strings.TrimRight(*base, "/"), id)
	method := http.MethodGet
	var body io.Reader
	contentType := ""
	switch action {
	case "upload":
		if fs.NArg() != 2 {
			return errors.New("usage: awf ticket attachment upload ID FILE")
		}
		f, err := os.Open(fs.Arg(1))
		if err != nil {
			return err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() > 10<<20 {
			return errors.New("file must be regular and at most 10 MiB")
		}
		body = f
		method = http.MethodPost
		contentType = mime.TypeByExtension(filepath.Ext(info.Name()))
		if contentType == "" {
			contentType = "application/octet-stream"
		}
		q := url.Values{"filename": {info.Name()}, "stage": {*stage}, "commit": {*commit}}
		path += "?" + q.Encode()
	case "list":
		if fs.NArg() != 1 {
			return errors.New("usage: awf ticket attachment list ID")
		}
	case "download", "delete":
		if fs.NArg() != 2 {
			return errors.New("attachment ID is required")
		}
		aid, err := strconv.ParseInt(fs.Arg(1), 10, 64)
		if err != nil || aid <= 0 {
			return errors.New("attachment ID must be a positive integer")
		}
		path += fmt.Sprintf("/%d", aid)
		if action == "delete" {
			method = http.MethodDelete
		}
		if action == "download" && *dest == "" {
			return errors.New("--file destination is required")
		}
	default:
		return fmt.Errorf("unknown attachment command %q", action)
	}
	req, err := http.NewRequestWithContext(ctx, method, path, body)
	if err != nil {
		return err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("server returned %s: %s", resp.Status, strings.TrimSpace(string(b)))
	}
	if action == "download" {
		f, err := os.OpenFile(*dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0666)
		if err != nil {
			return err
		}
		_, err = io.Copy(f, resp.Body)
		closeErr := f.Close()
		if err != nil {
			os.Remove(*dest)
			return err
		}
		return closeErr
	}
	if action == "delete" {
		if *format == "json" {
			_, err = fmt.Fprintln(out, `{"deleted":true}`)
		} else {
			_, err = fmt.Fprintln(out, "Attachment deleted.")
		}
		return err
	}
	var value any
	if err = json.NewDecoder(resp.Body).Decode(&value); err != nil {
		return err
	}
	b, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, string(b))
	return err
}
