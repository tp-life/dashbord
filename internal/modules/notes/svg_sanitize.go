package notes

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
)

// allowedSVGTags maps lowercase tag names to canonical SVG casing.
var allowedSVGTags = map[string]string{
	"svg":            "svg",
	"g":              "g",
	"defs":           "defs",
	"symbol":         "symbol",
	"use":            "use",
	"rect":           "rect",
	"circle":         "circle",
	"ellipse":        "ellipse",
	"line":           "line",
	"polyline":       "polyline",
	"polygon":        "polygon",
	"path":           "path",
	"text":           "text",
	"tspan":          "tspan",
	"title":          "title",
	"desc":           "desc",
	"marker":         "marker",
	"lineargradient": "linearGradient",
	"radialgradient": "radialGradient",
	"stop":           "stop",
	"clippath":       "clipPath",
	"mask":           "mask",
	"pattern":        "pattern",
	"filter":         "filter",
	"fedropshadow":   "feDropShadow",
	"fegaussianblur": "feGaussianBlur",
	"feoffset":       "feOffset",
	"femerge":        "feMerge",
	"femergenode":    "feMergeNode",
	"fecolormatrix":  "feColorMatrix",
	"feflood":        "feFlood",
	"fecomposite":    "feComposite",
	"image":          "image",
	"style":          "style",
}

var (
	svgSafeImageDataRe = regexp.MustCompile(`^data:image/(?:png|jpeg|webp);base64,[A-Za-z0-9+/=\s]+$`)
	svgSafeFragRefRe   = regexp.MustCompile(`^#[A-Za-z0-9_.:-]+$`)
	svgCSSDangerRe     = regexp.MustCompile(`(?i)(@import|expression\s*\(|javascript:|vbscript:|behavior:|url\s*\(\s*['"]?\s*(?:https?:|//|javascript:|data:))`)
	svgAttrSafeURLRe   = regexp.MustCompile(`(?i)url\s*\(\s*['"]?\s*(#[A-Za-z0-9_.:-]+)\s*['"]?\s*\)`)
)

// svgFontDataRe matches the base64 font subsets Excalidraw embeds in its SVG exports. Fonts cannot run
// scripts or reach the network, so they are the only data: URLs allowed in CSS.
var svgFontDataRe = regexp.MustCompile(`url\(\s*['"]?data:font/(?:woff2|woff|ttf|otf);(?:charset=utf-8;)?base64,[A-Za-z0-9+/=]+['"]?\s*\)`)

// sanitizeSVGStyleText drops dangerous declarations, keeping embedded font subsets.
func sanitizeSVGStyleText(s string) string {
	var fonts []string
	masked := svgFontDataRe.ReplaceAllStringFunc(s, func(m string) string {
		fonts = append(fonts, m)
		return fmt.Sprintf("\x00%d\x00", len(fonts)-1)
	})
	if len(fonts) == 0 {
		return sanitizeSVGCSS(s)
	}
	// XML text cannot contain NUL, so a placeholder is always one of ours.
	return svgFontMaskRe.ReplaceAllStringFunc(sanitizeSVGCSS(masked), func(m string) string {
		i, err := strconv.Atoi(strings.Trim(m, "\x00"))
		if err != nil || i >= len(fonts) {
			return ""
		}
		return fonts[i]
	})
}

var svgFontMaskRe = regexp.MustCompile("\x00[0-9]+\x00")

func sanitizeSVGCSS(s string) string {
	if s == "" || svgCSSDangerRe.MatchString(s) {
		// Remove dangerous declarations line by line or rule by rule.
		var kept []string
		for _, part := range strings.Split(s, ";") {
			if svgCSSDangerRe.MatchString(part) {
				continue
			}
			kept = append(kept, part)
		}
		out := strings.Join(kept, ";")
		if svgCSSDangerRe.MatchString(out) {
			return ""
		}
		return out
	}
	return s
}

func isSafeSVGAttr(tagLower, nameLower, val string) (string, bool) {
	if strings.HasPrefix(nameLower, "on") {
		return "", false
	}
	v := strings.TrimSpace(val)
	switch nameLower {
	case "href", "xlink:href":
		if svgSafeFragRefRe.MatchString(v) {
			return v, true
		}
		if tagLower == "image" && svgSafeImageDataRe.MatchString(v) {
			return v, true
		}
		return "", false
	case "style":
		clean := sanitizeSVGStyleText(v)
		if clean == "" {
			return "", false
		}
		return clean, true
	case "xmlns", "xmlns:xlink":
		if v == "http://www.w3.org/2000/svg" || v == "http://www.w3.org/1999/xlink" {
			return v, true
		}
		return "", false
	}
	// Block javascript:/data: in any remaining presentation/link attributes.
	low := strings.ToLower(v)
	if strings.Contains(low, "javascript:") || strings.Contains(low, "vbscript:") || strings.Contains(low, "expression(") {
		return "", false
	}
	if strings.Contains(low, "url(") {
		// Only allow internal url(#id) references.
		stripped := svgAttrSafeURLRe.ReplaceAllString(v, "")
		if strings.Contains(strings.ToLower(stripped), "url(") {
			return "", false
		}
	}
	return val, true
}

// SanitizeSVG strips unsafe elements, event handlers, external references, and scripts from an
// SVG document while preserving vector geometry, gradients, markers, text, and compressed inline
// raster images. Returns "" if raw does not contain a valid <svg> root.
func SanitizeSVG(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	idx := strings.Index(strings.ToLower(raw), "<svg")
	if idx < 0 {
		return ""
	}
	raw = raw[idx:]

	dec := xml.NewDecoder(strings.NewReader(raw))
	dec.Strict = false
	dec.AutoClose = xml.HTMLAutoClose

	var out bytes.Buffer
	enc := xml.NewEncoder(&out)

	var stack []string
	skipDepth := 0
	inStyle := false
	sawRoot := false

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return ""
		}
		switch t := tok.(type) {
		case xml.StartElement:
			low := strings.ToLower(t.Name.Local)
			if skipDepth > 0 {
				skipDepth++
				continue
			}
			canon, ok := allowedSVGTags[low]
			if !ok {
				skipDepth = 1
				continue
			}
			if !sawRoot {
				if low != "svg" {
					continue
				}
				sawRoot = true
			}
			attrs := make([]xml.Attr, 0, len(t.Attr))
			hasXMLNS := false
			for _, a := range t.Attr {
				aName := a.Name.Local
				if a.Name.Space != "" && a.Name.Space != "http://www.w3.org/2000/svg" {
					switch a.Name.Space {
					case "xmlns":
						aName = "xmlns:" + a.Name.Local
					case "http://www.w3.org/1999/xlink", "xlink":
						aName = "xlink:" + a.Name.Local
					case "http://www.w3.org/XML/1998/namespace", "xml":
						aName = "xml:" + a.Name.Local
					default:
						continue
					}
				}
				aLow := strings.ToLower(aName)
				if aLow == "xmlns" {
					hasXMLNS = true
				}
				cleanVal, keep := isSafeSVGAttr(low, aLow, a.Value)
				if !keep {
					continue
				}
				attrs = append(attrs, xml.Attr{Name: xml.Name{Local: aName}, Value: cleanVal})
			}
			if low == "svg" && !hasXMLNS {
				attrs = append(attrs, xml.Attr{Name: xml.Name{Local: "xmlns"}, Value: "http://www.w3.org/2000/svg"})
			}
			if err := enc.EncodeToken(xml.StartElement{Name: xml.Name{Local: canon}, Attr: attrs}); err != nil {
				return ""
			}
			stack = append(stack, canon)
			if low == "style" {
				inStyle = true
			}

		case xml.EndElement:
			if skipDepth > 0 {
				skipDepth--
				continue
			}
			low := strings.ToLower(t.Name.Local)
			canon, ok := allowedSVGTags[low]
			if !ok || len(stack) == 0 {
				continue
			}
			// Pop matching tag from stack.
			if stack[len(stack)-1] == canon {
				stack = stack[:len(stack)-1]
				if low == "style" {
					inStyle = false
				}
				if err := enc.EncodeToken(xml.EndElement{Name: xml.Name{Local: canon}}); err != nil {
					return ""
				}
			}

		case xml.CharData:
			if skipDepth > 0 || !sawRoot || len(stack) == 0 {
				continue
			}
			data := string(t)
			if inStyle {
				data = sanitizeSVGStyleText(data)
			}
			if err := enc.EncodeToken(xml.CharData(data)); err != nil {
				return ""
			}
		}
	}
	// Close any unclosed tags defensively.
	for i := len(stack) - 1; i >= 0; i-- {
		_ = enc.EncodeToken(xml.EndElement{Name: xml.Name{Local: stack[i]}})
	}
	if !sawRoot || enc.Flush() != nil {
		return ""
	}
	return strings.TrimSpace(out.String())
}
