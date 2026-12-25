package httpin

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"

	"github.com/GrimbiXcode/Go-RED/internal/nodes/base"
	"github.com/GrimbiXcode/Go-RED/internal/nodes/httpserver"
)

// maxParts bounds the fields and files of one upload.
const maxParts = 1000

// payload turns the body into msg.payload and, for uploads, msg.req.files.
// If the endpoint does not take the body it answers the request and
// reports false.
func (n *Node) payload(w http.ResponseWriter, r *httpserver.Request) (payload any, files []any, ok bool) {
	body, _ := r.Body() // read by httpserver already
	contentType := r.Header.Get("Content-Type")
	if n.schema != nil {
		if !isJSON(contentType) {
			r.RefuseBody(http.StatusUnsupportedMediaType, "send application/json")
			return nil, nil, false
		}
		problems, err := checkSchema(n.schema, body)
		switch {
		case err != nil:
			r.RefuseBody(http.StatusBadRequest, "the body is not valid JSON")
			return nil, nil, false
		case len(problems) > 0:
			r.CountRefusal("the body does not match the schema")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "the body does not match the schema", "problems": problems})
			return nil, nil, false
		}
	}
	if n.SkipBodyParsing {
		return body, nil, true
	}
	if n.Upload {
		if kind, params, err := mime.ParseMediaType(contentType); err == nil && kind == "multipart/form-data" {
			fields, files, err := readParts(body, params["boundary"])
			if err != nil {
				r.RefuseBody(http.StatusBadRequest, "the upload could not be read")
				return nil, nil, false
			}
			return fields, files, true
		}
	}
	if isJSON(contentType) {
		var v any
		if json.Unmarshal(body, &v) == nil {
			return v, nil, true
		}
	}
	return base.TextOrBuffer(body), nil, true
}

// readParts splits a form with files as Node-RED does: the fields are the
// payload, every file is an object with its content in buffer.
func readParts(body []byte, boundary string) (map[string]any, []any, error) {
	fields, files := map[string]any{}, []any{}
	reader := multipart.NewReader(bytes.NewReader(body), boundary)
	for count := 0; ; count++ {
		part, err := reader.NextPart()
		if err == io.EOF { // not errors.Is: a form that was cut off wraps it
			return fields, files, nil
		}
		if err != nil {
			return nil, nil, err
		}
		if count == maxParts {
			return nil, nil, errors.New("too many parts")
		}
		data, err := io.ReadAll(part)
		if err != nil {
			return nil, nil, err
		}
		if part.FileName() == "" {
			fields[part.FormName()] = base.TextOrBuffer(data)
			continue
		}
		files = append(files, map[string]any{
			"fieldname":    part.FormName(),
			"originalname": part.FileName(), // without directories
			"mimetype":     part.Header.Get("Content-Type"),
			"size":         float64(len(data)),
			"buffer":       data,
		})
	}
}

func isJSON(contentType string) bool {
	return strings.Contains(strings.ToLower(contentType), "json")
}
