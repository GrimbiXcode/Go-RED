package emailout

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	netmail "net/mail"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/emersion/go-message/mail"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/registry"
)

// composed is a mail ready for the server.
type composed struct {
	from       string
	recipients []string
	data       []byte
}

type attachment struct {
	name, contentType, cid string
	content                []byte
}

var (
	markup     = regexp.MustCompile(`(?i)<[a-z][\s\S]*>`)
	headerName = regexp.MustCompile(`^[A-Za-z0-9-]+$`)
	lineBreaks = strings.NewReplacer("\r", " ", "\n", " ")
	// Headers the node writes itself.
	ownHeaders = map[string]bool{
		"from": true, "to": true, "cc": true, "bcc": true, "subject": true, "date": true, "message-id": true, "mime-version": true,
		"content-type": true, "content-transfer-encoding": true, "content-disposition": true,
	}
)

// compose builds the mail for msg. to are the configured recipients, user
// the default sender.
func compose(msg registry.Msg, to, user string) (*composed, error) {
	payload, ok := msg["payload"]
	if !ok {
		return nil, errors.New("msg.payload is missing")
	}
	var h mail.Header
	h.SetDate(time.Now())

	from, err := addresses(firstText(msg["from"], user))
	if err != nil || len(from) != 1 {
		return nil, fmt.Errorf("msg.from (or the user) must be one e-mail address")
	}
	h.SetAddressList("From", from)
	out := &composed{from: from[0].Address}

	fields := map[string]any{"To": msg["to"], "Cc": msg["cc"], "Bcc": msg["bcc"], "Reply-To": msg["replyTo"]}
	if to != "" {
		fields = map[string]any{"To": to}
	}
	for name, value := range fields {
		list, err := addresses(value)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if name != "Bcc" && len(list) > 0 {
			h.SetAddressList(name, list)
		}
		if name != "Reply-To" {
			for _, a := range list {
				out.recipients = append(out.recipients, a.Address)
			}
		}
	}
	if len(out.recipients) == 0 {
		return nil, errors.New("there is no recipient: set one in the node or in msg.to")
	}

	subject := firstText(msg["topic"], msg["title"], "Message from Go-RED")
	if msg["topic"] == "" {
		subject = ""
	}
	inReplyTo := firstText(msg["inReplyTo"])
	if received, _ := msg["header"].(map[string]any); firstText(received["message-id"]) != "" {
		inReplyTo = firstText(received["message-id"])
		subject = "Re: " + subject
	}
	setText := func(name, value string) {
		if value != "" {
			h.SetText(name, lineBreaks.Replace(value))
		}
	}
	setText("Subject", subject)
	setText("In-Reply-To", inReplyTo)
	if list, ok := msg["references"].([]any); ok {
		var ids []string
		for _, id := range list {
			ids = append(ids, base.ToString(id))
		}
		setText("References", strings.Join(ids, " "))
	} else {
		setText("References", firstText(msg["references"]))
	}
	switch msg["priority"] {
	case "high":
		h.Set("X-Priority", "1 (Highest)")
		h.Set("Importance", "High")
	case "low":
		h.Set("X-Priority", "5 (Lowest)")
		h.Set("Importance", "Low")
	}
	if headers, ok := msg["headers"].(map[string]any); ok {
		for name, value := range headers {
			if headerName.MatchString(name) && !ownHeaders[strings.ToLower(name)] {
				setText(name, base.ToString(value))
			}
		}
	}
	if err := h.GenerateMessageID(); err != nil {
		return nil, err
	}

	text, html, attachments, err := body(msg, payload)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := write(&buf, h, text, html, attachments); err != nil {
		return nil, err
	}
	out.data = buf.Bytes()
	return out, nil
}

// body splits the message into text, HTML and attachments.
func body(msg registry.Msg, payload any) (text, html string, attachments []attachment, err error) {
	if data, ok := payload.([]byte); ok {
		a := attachment{name: fileName(msg["filename"], "attachment"+extension(data)), content: data}
		if headers, ok := msg["headers"].(map[string]any); ok {
			a.contentType, _ = headers["content-type"].(string)
		}
		return firstText(msg["description"], "The file "+a.name+" is attached."), "", []attachment{a}, nil
	}
	text = base.ToString(payload)
	if markup.MatchString(text) {
		html = text
		if plain, ok := msg["plaintext"]; ok {
			text = base.ToString(plain)
		}
	}
	list, ok := msg["attachments"].([]any)
	if !ok && msg["attachments"] != nil {
		list = []any{msg["attachments"]}
	}
	for i, item := range list {
		a, err := readAttachment(item)
		if err != nil {
			return "", "", nil, fmt.Errorf("attachment %d: %w", i+1, err)
		}
		attachments = append(attachments, a)
	}
	return text, html, attachments, nil
}

func readAttachment(item any) (attachment, error) {
	m, ok := item.(map[string]any)
	if !ok {
		return attachment{}, errors.New("must be an object")
	}
	a := attachment{name: fileName(m["filename"], "attachment.bin"), contentType: firstText(m["contentType"]), cid: firstText(m["cid"])}
	switch content := m["content"].(type) {
	case []byte:
		a.content = content
	case string:
		a.content = []byte(content)
		if m["encoding"] == "base64" {
			decoded, err := base64.StdEncoding.DecodeString(content)
			if err != nil {
				return a, errors.New("content is not valid base64")
			}
			a.content = decoded
		}
	case nil:
		return a, errors.New("content is missing (files are not read from a path; use a file in node)")
	default:
		return a, errors.New("content must be text or a buffer")
	}
	return a, nil
}

func write(buf *bytes.Buffer, h mail.Header, text, html string, attachments []attachment) error {
	part := func(w *mail.InlineWriter, contentType, content string) error {
		var ih mail.InlineHeader
		ih.SetContentType(contentType, map[string]string{"charset": "utf-8"})
		p, err := w.CreatePart(ih)
		if err != nil {
			return err
		}
		_, _ = io.WriteString(p, content)
		return p.Close()
	}
	parts := func(w *mail.InlineWriter) error {
		if err := part(w, "text/plain", text); err != nil {
			return err
		}
		if html != "" {
			if err := part(w, "text/html", html); err != nil {
				return err
			}
		}
		return w.Close()
	}
	if len(attachments) == 0 {
		w, err := mail.CreateInlineWriter(buf, h)
		if err != nil {
			return err
		}
		return parts(w)
	}
	mw, err := mail.CreateWriter(buf, h)
	if err != nil {
		return err
	}
	inline, err := mw.CreateInline()
	if err != nil {
		return err
	}
	if err := parts(inline); err != nil {
		return err
	}
	for _, a := range attachments {
		var ah mail.AttachmentHeader
		contentType, params, err := mime.ParseMediaType(a.contentType)
		if err != nil {
			contentType, params, err = mime.ParseMediaType(mime.TypeByExtension(path.Ext(a.name)))
		}
		if err != nil {
			contentType, params = "application/octet-stream", nil
		}
		ah.SetContentType(contentType, params)
		ah.SetFilename(a.name)
		ah.Set("Content-Transfer-Encoding", "base64")
		if a.cid != "" {
			ah.Set("Content-Id", "<"+strings.Trim(lineBreaks.Replace(a.cid), "<> ")+">")
			ah.SetContentDisposition("inline", map[string]string{"filename": a.name})
		}
		w, err := mw.CreateAttachment(ah)
		if err != nil {
			return err
		}
		if _, err := w.Write(a.content); err != nil {
			return err
		}
		if err := w.Close(); err != nil {
			return err
		}
	}
	return mw.Close()
}

// addresses reads "a@b.c, Name <d@e.f>" or an array of such texts.
func addresses(value any) ([]*mail.Address, error) {
	var texts []string
	if list, ok := value.([]any); ok {
		for _, item := range list {
			texts = append(texts, base.ToString(item))
		}
	} else {
		texts = []string{firstText(value)}
	}
	var out []*mail.Address
	for _, text := range texts {
		// Semicolons and a trailing separator are common in hand-written lists.
		text = strings.Trim(strings.ReplaceAll(text, ";", ","), ", \t\r\n")
		if text == "" {
			continue
		}
		list, err := netmail.ParseAddressList(text)
		if err != nil {
			return nil, fmt.Errorf("%q is not a list of e-mail addresses", text)
		}
		out = append(out, list...)
	}
	return out, nil
}

// firstText is the first value that is a text with content.
func firstText(values ...any) string {
	for _, v := range values {
		if s, ok := v.(string); ok && s != "" {
			return s
		}
	}
	return ""
}

func fileName(value any, fallback string) string {
	name := path.Base(strings.ReplaceAll(firstText(value), `\`, "/"))
	if name == "." || name == "/" {
		return fallback
	}
	return lineBreaks.Replace(name)
}

// extension guesses the file type of an unnamed buffer.
func extension(data []byte) string {
	for magic, ext := range map[string]string{"\xff\xd8": ".jpg", "GIF": ".gif", "BM": ".bmp", "\x89PNG": ".png", "%PDF": ".pdf"} {
		if bytes.HasPrefix(data, []byte(magic)) {
			return ext
		}
	}
	return ".bin"
}
