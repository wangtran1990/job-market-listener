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
	pdfMaxStdoutBytes   = 2 << 20 // 2MB cap on pdftotext stdout
	pdfMaxStderrBytes   = 4 << 10 // 4KB cap on pdftotext stderr
	docxMaxZipEntries   = 256
	docxMaxUncompressed = 10 << 20 // 10MB cap on document.xml
	docxMaxXMLDepth     = 128
	docxMaxXMLTokens    = 250_000
	docxMaxTextLen      = 200_000 // cap on extracted text
)

// ParseCV extracts plain text from a PDF or DOCX file.
// Magic bytes are checked (%PDF for PDF, PK for DOCX). Temporary files are
// removed via defer; CV content is never persisted.
func ParseCV(ctx context.Context, fileBytes []byte) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	switch {
	case bytes.HasPrefix(fileBytes, []byte("%PDF")):
		return parsePDF(ctx, fileBytes)
	case bytes.HasPrefix(fileBytes, []byte("PK")):
		return parseDOCX(fileBytes)
	default:
		return "", errors.New("unsupported file type: expected PDF (%PDF) or DOCX (PK)")
	}
}

type limitedBuffer struct {
	buf bytes.Buffer
	max int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if rem := b.max - b.buf.Len(); rem > 0 {
		if len(p) > rem {
			b.buf.Write(p[:rem])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

func parsePDF(ctx context.Context, data []byte) (string, error) {
	tmp, err := os.CreateTemp("", "cv-*.pdf")
	if err != nil {
		return "", fmt.Errorf("create temp pdf: %w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)

	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("chmod temp pdf: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("write temp pdf: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("close temp pdf: %w", err)
	}

	pdfCtx, cancel := context.WithTimeout(ctx, pdfTimeout)
	defer cancel()

	var stdout, stderr limitedBuffer
	stdout.max = pdfMaxStdoutBytes
	stderr.max = pdfMaxStderrBytes

	cmd := exec.CommandContext(pdfCtx, "pdftotext", "-layout", "--", tmpPath, "-")
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("pdftotext: %w: %s", err, strings.TrimSpace(stderr.buf.String()))
	}

	text := strings.TrimSpace(stdout.buf.String())
	if len(text) < pdfMinTextLen {
		return "", fmt.Errorf("extracted PDF text too short (%d chars, minimum %d): likely a scan/image PDF", len(text), pdfMinTextLen)
	}
	return text, nil
}

type boundedReader struct {
	r   io.Reader
	n   int64
	max int64
}

func (b *boundedReader) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	b.n += int64(n)
	if b.n > b.max {
		return n, fmt.Errorf("document.xml exceeds max uncompressed size (%d bytes)", b.max)
	}
	return n, err
}

func parseDOCX(data []byte) (string, error) {
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", fmt.Errorf("open docx zip: %w", err)
	}
	if len(r.File) > docxMaxZipEntries {
		return "", fmt.Errorf("docx contains too many zip entries (%d, max %d)", len(r.File), docxMaxZipEntries)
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

	limited := &boundedReader{
		r:   io.LimitReader(rc, docxMaxUncompressed+1),
		max: docxMaxUncompressed,
	}

	dec := xml.NewDecoder(limited)
	var buf strings.Builder
	var depth, tokens, textDepth int
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("decode document.xml: %w", err)
		}
		tokens++
		if tokens > docxMaxXMLTokens {
			return "", fmt.Errorf("document.xml exceeds max XML tokens (%d)", docxMaxXMLTokens)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if depth > docxMaxXMLDepth {
				return "", fmt.Errorf("document.xml exceeds max XML depth (%d)", docxMaxXMLDepth)
			}
			if t.Name.Local == "t" {
				textDepth++
			}
		case xml.EndElement:
			if t.Name.Local == "t" && textDepth > 0 {
				textDepth--
				if textDepth == 0 {
					buf.WriteString("\n")
				}
			}
			if depth > 0 {
				depth--
			}
		case xml.CharData:
			if textDepth > 0 {
				buf.Write(t)
				if buf.Len() > docxMaxTextLen {
					return "", fmt.Errorf("document.xml text exceeds %d characters", docxMaxTextLen)
				}
			}
		}
	}
	return strings.TrimSpace(buf.String()), nil
}
