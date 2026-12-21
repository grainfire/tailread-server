package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

const maxBody = 32 << 20

func Add(args []string) error {
	return add(args, os.Stdin, os.Stdout)
}

func add(args []string, stdin io.Reader, stdout io.Writer) error {
	flags := flag.NewFlagSet("tailread add", flag.ContinueOnError)
	title := flags.String("title", "", "item title")
	agent := flags.String("agent", "", "source agent")
	note := flags.String("note", "", "short note to remember the item by (at most 2000 characters)")
	flags.StringVar(note, "m", "", "same as -note")
	key := flags.String("key", "", "idempotency key for this save")
	var tagList multiFlag
	flags.Var(&tagList, "tag", "tag for the item (repeat, or separate with commas)")
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "Usage: tailread add [flags] <URL|file|->")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 1 {
		return errors.New("usage: tailread add [flags] <URL|file|->")
	}
	if err := checkNote(*note); err != nil {
		return err
	}

	base, _, err := resolveHub()
	if err != nil {
		return err
	}
	fields := map[string]string{"title": *title, "source_agent": *agent, "note": *note}
	var body bytes.Buffer
	contentType, err := encode(&body, flags.Arg(0), stdin, fields, tagList)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, base+"/v1/items", &body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", contentType)
	if *key != "" {
		req.Header.Set("Idempotency-Key", *key)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	var result struct {
		ID    string `json:"id"`
		Error string `json:"error"`
	}
	err = json.Unmarshal(data, &result)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if result.Error != "" {
			return fmt.Errorf("hub returned %s: %s", resp.Status, result.Error)
		}
		return fmt.Errorf("hub returned %s", resp.Status)
	}
	if err != nil || result.ID == "" {
		return errors.New("hub returned an invalid item")
	}
	_, err = fmt.Fprintln(stdout, strings.TrimSpace(string(data)))
	return err
}

func encode(dst *bytes.Buffer, src string, in io.Reader, fields map[string]string, tags []string) (string, error) {
	lower := strings.ToLower(src)
	if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") {
		fields["url"] = src
	} else {
		if src != "-" {
			f, err := os.Open(src)
			if err != nil {
				return "", err
			}
			defer f.Close()
			in = f
			if fields["title"] == "" {
				fields["title"] = filepath.Base(src)
			}
		}
		data, err := io.ReadAll(io.LimitReader(in, maxBody+1))
		if err != nil {
			return "", err
		}
		if len(data) > maxBody {
			return "", errors.New("input exceeds 32 MiB")
		}
		if bytes.HasPrefix(data, []byte("%PDF-")) || strings.HasSuffix(lower, ".pdf") {
			w := multipart.NewWriter(dst)
			for name, value := range fields {
				if err := w.WriteField(name, value); err != nil {
					return "", err
				}
			}
			for _, tag := range tags {
				if err := w.WriteField("tags", tag); err != nil {
					return "", err
				}
			}
			file, err := w.CreateFormFile("file", "upload.pdf")
			if err != nil {
				return "", err
			}
			if _, err = file.Write(data); err != nil {
				return "", err
			}
			return w.FormDataContentType(), w.Close()
		}
		if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 || len(bytes.TrimSpace(data)) == 0 {
			return "", errors.New("expected nonempty UTF-8 text, Markdown or a PDF")
		}
		fields["text"] = string(data)
	}
	payload := map[string]any{}
	for name, value := range fields {
		payload[name] = value
	}
	if len(tags) > 0 {
		payload["tags"] = tags
	}
	enc := json.NewEncoder(dst)
	enc.SetEscapeHTML(false)
	return "application/json", enc.Encode(payload)
}

var client = http.Client{
	Timeout:       90 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}
