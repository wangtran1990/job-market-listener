// Package cv implements CV parsing and matching (§5).
package cv

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

const (
	pdfMinTextLen       = 200
	pdfTimeout          = 20 * time.Second
	docxMaxUncompressed = 10 << 20 // 10MB cap on document.xml
	docxMaxTextLen      = 200_000  // cap on extracted text
)

// ParseCV extracts plain text from a PDF or DOCX file.
// Magic bytes are checked (%PDF for PDF, PK for DOCX). Temporary files are
// removed via defer; CV content is never persisted.
func ParseCV(fileBytes []byte) (string, error) {
	switch {
	case bytes.HasPrefix(fileBytes, []byte("%PDF")):
		return parsePDF(fileBytes)
	case bytes.HasPrefix(fileBytes, []byte("PK")):
		return parseDOCX(fileBytes)
	default:
		return "", errors.New("unsupported file type: expected PDF (%PDF) or DOCX (PK)")
	}
}

func parsePDF(data []byte) (string, error) {
	tmp, err := os.CreateTemp("", "cv-*.pdf")
	if err != nil {
		return "", fmt.Errorf("create temp pdf: %w", err)
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return "", fmt.Errorf("write temp pdf: %w", err)
	}
	tmp.Close()
	defer os.Remove(tmpPath)

	ctx, cancel := context.WithTimeout(context.Background(), pdfTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "pdftotext", "-layout", tmpPath, "-").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("pdftotext: %w: %s", err, string(out))
	}
	text := strings.TrimSpace(string(out))
	if len(text) < pdfMinTextLen {
		return "", fmt.Errorf("extracted PDF text too short (%d chars, minimum %d): likely a scan/image PDF", len(text), pdfMinTextLen)
	}
	return text, nil
}

func parseDOCX(data []byte) (string, error) {
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", fmt.Errorf("open docx zip: %w", err)
	}
	var docXML *zip.File
	for _, f := range r.File {
		if f.Name == "word/document.xml" {
			docXML = f
			break
		}
	}
	if docXML == nil {
		return "", errors.New("word/document.xml not found in docx")
	}
	if docXML.UncompressedSize64 > docxMaxUncompressed {
		return "", fmt.Errorf("document.xml too large (%d bytes, max %d)", docXML.UncompressedSize64, docxMaxUncompressed)
	}
	rc, err := docXML.Open()
	if err != nil {
		return "", fmt.Errorf("open document.xml: %w", err)
	}
	defer rc.Close()
	limited := io.LimitReader(rc, docxMaxUncompressed)

	dec := xml.NewDecoder(limited)
	var buf strings.Builder
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("decode document.xml: %w", err)
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "t" {
			var t string
			if err := dec.DecodeElement(&t, &se); err != nil {
				return "", fmt.Errorf("decode w:t: %w", err)
			}
			buf.WriteString(t)
			buf.WriteString("\n")
			if buf.Len() > docxMaxTextLen {
				return "", fmt.Errorf("document.xml text exceeds %d characters", docxMaxTextLen)
			}
		}
	}
	return strings.TrimSpace(buf.String()), nil
}
