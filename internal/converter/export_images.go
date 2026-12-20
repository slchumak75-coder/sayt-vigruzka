package converter

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path"
	"regexp"
	"strings"

	"github.com/xuri/excelize/v2"
)

type exportedPicture struct {
	picture embeddedPicture
	row     int
	column  int
}

var (
	worksheetCellReference = regexp.MustCompile(`<c\b[^>]*\br="([A-Z]+[0-9]+)"`)
	worksheetDimensionTag  = regexp.MustCompile(`<dimension\b[^>]*>`)
	worksheetDimensionRef  = regexp.MustCompile(`\bref="[^"]*"`)
)

func updateWorksheetDimension(sheet []byte, pictures []exportedPicture) ([]byte, error) {
	maxColumn, maxRow := 1, 1
	for _, match := range worksheetCellReference.FindAllSubmatch(sheet, -1) {
		column, row, err := excelize.CellNameToCoordinates(string(match[1]))
		if err != nil {
			continue
		}
		if column > maxColumn {
			maxColumn = column
		}
		if row > maxRow {
			maxRow = row
		}
	}
	for _, picture := range pictures {
		if picture.column > maxColumn {
			maxColumn = picture.column
		}
		if picture.row > maxRow {
			maxRow = picture.row
		}
	}
	lastCell, err := excelize.CoordinatesToCellName(maxColumn, maxRow)
	if err != nil {
		return nil, err
	}
	dimensionTag := worksheetDimensionTag.Find(sheet)
	if len(dimensionTag) == 0 {
		return nil, fmt.Errorf("generated worksheet has no dimension element")
	}
	ref := worksheetDimensionRef.Find(dimensionTag)
	if len(ref) == 0 {
		return nil, fmt.Errorf("generated worksheet dimension has no ref attribute")
	}
	dimensionRef := `ref="A1:` + lastCell + `"`
	if maxColumn == 1 && maxRow == 1 {
		dimensionRef = `ref="A1"`
	}
	updatedTag := worksheetDimensionRef.ReplaceAll(dimensionTag, []byte(dimensionRef))
	updatedSheet := make([]byte, 0, len(sheet)+len(updatedTag)-len(dimensionTag))
	start := strings.Index(string(sheet), string(dimensionTag))
	if start < 0 {
		return nil, fmt.Errorf("generated worksheet dimension tag could not be located")
	}
	updatedSheet = append(updatedSheet, sheet[:start]...)
	updatedSheet = append(updatedSheet, updatedTag...)
	updatedSheet = append(updatedSheet, sheet[start+len(dimensionTag):]...)
	return updatedSheet, nil
}

// attachExportedPictures adds original image bytes to the generated workbook's
// OOXML drawing package. Excelize does not accept WebP, so this deliberately
// writes the standard drawing parts directly instead of decoding/re-encoding.
func attachExportedPictures(xlsxPath string, pictures []exportedPicture) error {
	if len(pictures) == 0 {
		return nil
	}
	input, err := zip.OpenReader(xlsxPath)
	if err != nil {
		return fmt.Errorf("open generated xlsx for image insertion: %w", err)
	}
	defer input.Close()

	const (
		sheetPath        = "xl/worksheets/sheet1.xml"
		sheetRelsPath    = "xl/worksheets/_rels/sheet1.xml.rels"
		contentTypesPath = "[Content_Types].xml"
		drawingPath      = "xl/drawings/drawing1.xml"
		drawingRelsPath  = "xl/drawings/_rels/drawing1.xml.rels"
	)
	files := make(map[string][]byte, len(input.File))
	for _, file := range input.File {
		reader, openErr := file.Open()
		if openErr != nil {
			return openErr
		}
		data, readErr := io.ReadAll(reader)
		_ = reader.Close()
		if readErr != nil {
			return readErr
		}
		files[file.Name] = data
	}
	sheet, ok := files[sheetPath]
	if !ok {
		return fmt.Errorf("generated workbook is missing %s", sheetPath)
	}
	sheet, err = updateWorksheetDimension(sheet, pictures)
	if err != nil {
		return fmt.Errorf("update output worksheet dimension: %w", err)
	}
	contentTypes, ok := files[contentTypesPath]
	if !ok {
		return fmt.Errorf("generated workbook is missing content types")
	}

	if strings.Contains(string(sheet), "<drawing ") {
		return fmt.Errorf("generated worksheet already contains drawings")
	}
	sheetXML := string(sheet)
	if !strings.Contains(sheetXML, "xmlns:r=") {
		sheetXML = strings.Replace(sheetXML, "<worksheet ", `<worksheet xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" `, 1)
	}
	sheetXML = strings.Replace(sheetXML, "</worksheet>", `<drawing r:id="rIdExportImages"/></worksheet>`, 1)
	sheet = []byte(sheetXML)
	sheetRels := files[sheetRelsPath]
	if len(sheetRels) == 0 {
		sheetRels = []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"></Relationships>`)
	}
	sheetRelsXML := strings.Replace(string(sheetRels), "</Relationships>", `<Relationship Id="rIdExportImages" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/drawing" Target="../drawings/drawing1.xml"/></Relationships>`, 1)
	sheetRels = []byte(sheetRelsXML)

	var drawing strings.Builder
	drawing.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><xdr:wsDr xmlns:xdr="http://schemas.openxmlformats.org/drawingml/2006/spreadsheetDrawing" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">`)
	var drawingRels strings.Builder
	drawingRels.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`)
	seenExtensions := map[string]bool{}
	for index, item := range pictures {
		if item.row < 1 || item.column < 1 || len(item.picture.Data) == 0 {
			continue
		}
		ext := strings.ToLower(item.picture.Extension)
		if !strings.HasPrefix(ext, ".") || embeddedImageMIME("image"+ext) == "" {
			return fmt.Errorf("unsupported embedded image extension %q", ext)
		}
		mediaName := fmt.Sprintf("image_export_%d%s", index+1, ext)
		mediaPath := "xl/media/" + mediaName
		files[mediaPath] = item.picture.Data
		if !seenExtensions[ext] && !strings.Contains(string(contentTypes), `Extension="`+strings.TrimPrefix(ext, ".")+`"`) {
			contentTypes = []byte(strings.Replace(string(contentTypes), "</Types>", `<Default Extension="`+strings.TrimPrefix(ext, ".")+`" ContentType="`+item.picture.MIMEType+`"/></Types>`, 1))
			seenExtensions[ext] = true
		}
		relID := fmt.Sprintf("rIdImage%d", index+1)
		drawingRels.WriteString(fmt.Sprintf(`<Relationship Id="%s" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="../media/%s"/>`, relID, mediaName))
		width, height := item.picture.WidthEMU, item.picture.HeightEMU
		if width <= 0 {
			width = 1143000 // 120 px at 96 DPI
		}
		if height <= 0 {
			height = 1143000
		}
		col, row := item.column-1, item.row-1
		drawing.WriteString(fmt.Sprintf(`<xdr:oneCellAnchor><xdr:from><xdr:col>%d</xdr:col><xdr:colOff>0</xdr:colOff><xdr:row>%d</xdr:row><xdr:rowOff>0</xdr:rowOff></xdr:from><xdr:ext cx="%d" cy="%d"/><xdr:pic><xdr:nvPicPr><xdr:cNvPr id="%d" name="Export image %d"/><xdr:cNvPicPr><a:picLocks noChangeAspect="1"/></xdr:cNvPicPr></xdr:nvPicPr><xdr:blipFill><a:blip r:embed="%s"/><a:stretch><a:fillRect/></a:stretch></xdr:blipFill><xdr:spPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="%d" cy="%d"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></xdr:spPr></xdr:pic><xdr:clientData/></xdr:oneCellAnchor>`, col, row, width, height, index+1, index+1, relID, width, height))
	}
	drawing.WriteString(`</xdr:wsDr>`)
	drawingRels.WriteString(`</Relationships>`)
	if !strings.Contains(string(contentTypes), `PartName="/xl/drawings/drawing1.xml"`) {
		contentTypes = []byte(strings.Replace(string(contentTypes), "</Types>", `<Override PartName="/xl/drawings/drawing1.xml" ContentType="application/vnd.openxmlformats-officedocument.drawing+xml"/></Types>`, 1))
	}
	files[sheetPath] = sheet
	files[sheetRelsPath] = sheetRels
	files[contentTypesPath] = contentTypes
	files[drawingPath] = []byte(drawing.String())
	files[drawingRelsPath] = []byte(drawingRels.String())

	temp, err := os.CreateTemp(path.Dir(xlsxPath), ".xlsx-images-*.tmp")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	writer := zip.NewWriter(temp)
	for _, file := range input.File {
		if _, changed := files[file.Name]; !changed {
			continue
		}
		if err := writerEntry(writer, file.Name, files[file.Name]); err != nil {
			_ = writer.Close()
			_ = temp.Close()
			return err
		}
		delete(files, file.Name)
	}
	for name, data := range files {
		if err := writerEntry(writer, name, data); err != nil {
			_ = writer.Close()
			_ = temp.Close()
			return err
		}
	}
	if err := writer.Close(); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := input.Close(); err != nil {
		return err
	}
	return os.Rename(tempPath, xlsxPath)
}

func writerEntry(writer *zip.Writer, name string, data []byte) error {
	header := &zip.FileHeader{Name: name, Method: zip.Deflate}
	entry, err := writer.CreateHeader(header)
	if err != nil {
		return err
	}
	_, err = entry.Write(data)
	return err
}
