package converter

import (
	"archive/zip"
	"encoding/base64"
	"encoding/xml"
	"io"
	"path"
	"strings"

	"github.com/xuri/excelize/v2"
)

const (
	relationshipNamespace = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
)

type embeddedPicture struct {
	Data      []byte
	MIMEType  string
	Extension string
	WidthEMU  int64
	HeightEMU int64
}

func (picture embeddedPicture) dataURL() string {
	return "data:" + picture.MIMEType + ";base64," + base64.StdEncoding.EncodeToString(picture.Data)
}

// embeddedImageDataURLs reads picture bytes directly from the XLSX package. This
// avoids relying on the image decoder in the spreadsheet library, which may not
// recognize newer formats such as WebP even though the browser can display them.
func embeddedImageDataURLs(xlsxPath, sheetName string) map[string]string {
	pictures := embeddedPicturesFromXLSX(xlsxPath, sheetName)
	result := make(map[string]string, len(pictures))
	for cell, picture := range pictures {
		result[cell] = picture.dataURL()
	}
	return result
}

func embeddedPicturesFromXLSX(xlsxPath, sheetName string) map[string]embeddedPicture {
	result := make(map[string]embeddedPicture)
	book, err := zip.OpenReader(xlsxPath)
	if err != nil {
		return result
	}
	defer book.Close()

	files := make(map[string]*zip.File, len(book.File))
	for _, file := range book.File {
		files[cleanPackagePath(file.Name)] = file
	}

	workbookPath := "xl/workbook.xml"
	workbookFile := files[workbookPath]
	workbookData, err := readPackageFile(workbookFile)
	if err != nil {
		return result
	}
	sheetRelID := ""
	decoder := xml.NewDecoder(strings.NewReader(string(workbookData)))
	for {
		token, tokenErr := decoder.Token()
		if tokenErr != nil {
			break
		}
		start, ok := token.(xml.StartElement)
		if !ok || start.Name.Local != "sheet" {
			continue
		}
		if xmlAttribute(start.Attr, "name", "") != sheetName {
			continue
		}
		sheetRelID = xmlAttribute(start.Attr, "id", relationshipNamespace)
		break
	}
	if sheetRelID == "" {
		return result
	}

	workbookRelsPath := "xl/_rels/workbook.xml.rels"
	workbookRelsData, err := readPackageFile(files[workbookRelsPath])
	if err != nil {
		return result
	}
	workbookTargets := parseRelationshipTargets(workbookRelsData)
	sheetTarget, ok := workbookTargets[sheetRelID]
	if !ok {
		return result
	}
	sheetPath := resolvePackageTarget(workbookPath, sheetTarget)
	sheetData, err := readPackageFile(files[sheetPath])
	if err != nil {
		return result
	}

	sheetDecoder := xml.NewDecoder(strings.NewReader(string(sheetData)))
	drawingRelID := ""
	for {
		token, tokenErr := sheetDecoder.Token()
		if tokenErr != nil {
			break
		}
		start, ok := token.(xml.StartElement)
		if !ok || start.Name.Local != "drawing" {
			continue
		}
		drawingRelID = xmlAttribute(start.Attr, "id", relationshipNamespace)
		break
	}
	if drawingRelID == "" {
		return result
	}

	sheetRelsPath := relationshipPartPath(sheetPath)
	sheetRelsData, err := readPackageFile(files[sheetRelsPath])
	if err != nil {
		return result
	}
	sheetTargets := parseRelationshipTargets(sheetRelsData)
	drawingTarget, ok := sheetTargets[drawingRelID]
	if !ok {
		return result
	}
	drawingPath := resolvePackageTarget(sheetPath, drawingTarget)
	drawingData, err := readPackageFile(files[drawingPath])
	if err != nil {
		return result
	}
	drawingRelsData, err := readPackageFile(files[relationshipPartPath(drawingPath)])
	if err != nil {
		return result
	}
	drawingTargets := parseRelationshipTargets(drawingRelsData)

	decoder = xml.NewDecoder(strings.NewReader(string(drawingData)))
	for {
		token, tokenErr := decoder.Token()
		if tokenErr != nil {
			break
		}
		start, ok := token.(xml.StartElement)
		if !ok || (start.Name.Local != "oneCellAnchor" && start.Name.Local != "twoCellAnchor") {
			continue
		}
		var anchor struct {
			From struct {
				Column int `xml:"col"`
				Row    int `xml:"row"`
			} `xml:"from"`
			Extent struct {
				Width  int64 `xml:"cx,attr"`
				Height int64 `xml:"cy,attr"`
			} `xml:"ext"`
			Picture struct {
				BlipFill struct {
					Blip struct {
						Embed string `xml:"embed,attr"`
					} `xml:"blip"`
				} `xml:"blipFill"`
			} `xml:"pic"`
		}
		if decoder.DecodeElement(&anchor, &start) != nil || anchor.Picture.BlipFill.Blip.Embed == "" {
			continue
		}
		target, found := drawingTargets[anchor.Picture.BlipFill.Blip.Embed]
		if !found {
			continue
		}
		mediaPath := resolvePackageTarget(drawingPath, target)
		mimeType := embeddedImageMIME(mediaPath)
		if mimeType == "" {
			continue
		}
		media, readErr := readPackageFileLimited(files[mediaPath], maxEmbeddedPreviewImageBytes)
		if readErr != nil || len(media) == 0 {
			continue
		}
		cell, cellErr := cellNameFromDrawingAnchor(anchor.From.Column, anchor.From.Row)
		if cellErr != nil {
			continue
		}
		if _, exists := result[cell]; !exists {
			result[cell] = embeddedPicture{
				Data: media, MIMEType: mimeType, Extension: strings.ToLower(path.Ext(mediaPath)),
				WidthEMU: anchor.Extent.Width, HeightEMU: anchor.Extent.Height,
			}
		}
	}
	return result
}

func cellNameFromDrawingAnchor(column, row int) (string, error) {
	// Column and row indexes in drawing anchors are zero-based; converting to
	// cell coordinates is kept here to make that convention explicit.
	return excelize.CoordinatesToCellName(column+1, row+1)
}

func xmlAttribute(attributes []xml.Attr, localName, namespace string) string {
	for _, attribute := range attributes {
		if attribute.Name.Local == localName && (namespace == "" || attribute.Name.Space == namespace) {
			return attribute.Value
		}
	}
	return ""
}

func parseRelationshipTargets(data []byte) map[string]string {
	targets := make(map[string]string)
	decoder := xml.NewDecoder(strings.NewReader(string(data)))
	for {
		token, err := decoder.Token()
		if err != nil {
			break
		}
		start, ok := token.(xml.StartElement)
		if !ok || start.Name.Local != "Relationship" {
			continue
		}
		id := xmlAttribute(start.Attr, "Id", "")
		target := xmlAttribute(start.Attr, "Target", "")
		if id != "" && target != "" {
			targets[id] = target
		}
	}
	return targets
}

func relationshipPartPath(sourcePart string) string {
	return path.Join(path.Dir(sourcePart), "_rels", path.Base(sourcePart)+".rels")
}

func resolvePackageTarget(sourcePart, target string) string {
	if strings.HasPrefix(target, "/") {
		return cleanPackagePath(target)
	}
	return cleanPackagePath(path.Join(path.Dir(sourcePart), target))
}

func cleanPackagePath(value string) string {
	return strings.TrimPrefix(path.Clean(value), "/")
}

func readPackageFile(file *zip.File) ([]byte, error) {
	return readPackageFileLimited(file, 0)
}

func readPackageFileLimited(file *zip.File, maxBytes int64) ([]byte, error) {
	if file == nil {
		return nil, io.ErrUnexpectedEOF
	}
	reader, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	if maxBytes > 0 {
		data, err := io.ReadAll(io.LimitReader(reader, maxBytes+1))
		if err != nil {
			return nil, err
		}
		if int64(len(data)) > maxBytes {
			return nil, io.ErrUnexpectedEOF
		}
		return data, nil
	}
	return io.ReadAll(reader)
}

func embeddedImageMIME(mediaPath string) string {
	switch strings.ToLower(path.Ext(mediaPath)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".bmp":
		return "image/bmp"
	default:
		return ""
	}
}
