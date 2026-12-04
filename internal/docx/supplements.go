package docx

import (
	"encoding/xml"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/juliosouzam/pdf-extract/internal/document"
)

type sectionInfo struct {
	First, Last            int
	HeaderRefs, FooterRefs map[string]string
	TitlePage              bool
	PageStart              int
	EvenAndOdd             bool
}

type noteRef struct {
	Kind string
	ID   string
}

type supplementImage struct {
	ID        string
	Transform mediaTransform
}

type supplementParagraph struct {
	Text   string
	Images []supplementImage
}

// augmentPages appends only linked parts selected by section and note
// references. It does not decode pixels or invoke OCR.
func augmentPages(p parts, main string, links map[string]relationship, pages []document.Page, sections []sectionInfo, notes map[int][]noteRef, mediaLimit, outputLimit int64) error {
	if len(pages) == 0 {
		return nil
	}
	if len(sections) == 0 {
		sections = []sectionInfo{{First: 1, Last: len(pages)}}
	}
	inheritSectionReferences(p, main, links, sections)
	cache := make(map[string][]supplementParagraph)
	noteCache := make(map[string]map[string][]supplementParagraph)
	state := linkedState{mediaLimit: mediaLimit, remainingText: outputLimit, remainingItems: 250000, relationships: make(map[string]map[string]relationship), media: make(map[linkedMediaKey]document.Image)}
	sectionIndex := 0
	for i := range pages {
		if err := augmentPage(p, main, links, &pages[i], sections, &sectionIndex, notes[pages[i].Number], cache, noteCache, &state); err != nil {
			return err
		}
	}
	return nil
}

func augmentPage(
	p parts, main string, links map[string]relationship, page *document.Page,
	sections []sectionInfo, sectionIndex *int, notes []noteRef,
	cache map[string][]supplementParagraph, noteCache map[string]map[string][]supplementParagraph, state *linkedState,
) error {
	bodyBlocks, bodySpans, bodyImages := page.Blocks, page.Spans, page.Images
	page.Blocks, page.Spans, page.Images = nil, nil, nil
	for *sectionIndex+1 < len(sections) && sections[*sectionIndex].Last < page.Number {
		*sectionIndex++
	}
	section := sections[*sectionIndex]
	if *sectionIndex+1 < len(sections) && sections[*sectionIndex+1].First <= page.Number {
		markSupplementIncomplete(page, "DOCX: continuous sections share a logical page; header and footer use its opening section")
	}
	if err := appendSectionKind(p, main, links, page, page.Number, section, "header", cache, state); err != nil {
		return err
	}
	page.Blocks = append(page.Blocks, bodyBlocks...)
	page.Spans = append(page.Spans, bodySpans...)
	page.Images = append(page.Images, bodyImages...)
	if err := appendNoteParts(p, main, links, page, notes, noteCache, state); err != nil {
		return err
	}
	if err := appendSectionKind(p, main, links, page, page.Number, section, "footer", cache, state); err != nil {
		return err
	}
	for j := range page.Spans {
		page.Spans[j].Order = j + 1
	}
	for j := range page.Images {
		page.Images[j].ID = fmt.Sprintf("p%d-image-%d", page.Number, j+1)
		page.Images[j].SourceOrder = j + 1
	}
	page.BlankNative = len(page.Blocks) == 0 && len(page.Images) == 0 && !page.Partial
	return nil
}

type linkedMediaKey struct {
	target string
	crop   mediaTransform
}
type linkedState struct {
	mediaLimit, remainingText int64
	remainingItems            int
	relationships             map[string]map[string]relationship
	media                     map[linkedMediaKey]document.Image
}

func appendSectionKind(p parts, main string, links map[string]relationship, page *document.Page, number int, section sectionInfo, kind string, cache map[string][]supplementParagraph, state *linkedState) error {
	variants := []string{"default"}
	logicalNumber := number
	if section.PageStart > 0 {
		logicalNumber = section.PageStart + number - section.First
	}
	if section.TitlePage && number == section.First {
		variants = []string{"first"}
	} else if section.EvenAndOdd && logicalNumber%2 == 0 {
		variants = []string{"even"}
	}
	refs := section.HeaderRefs
	if kind == "footer" {
		refs = section.FooterRefs
	}
	for _, variant := range variants {
		relID := refs[variant]
		if relID == "" {
			continue
		}
		link, ok := links[relID]
		if !ok || !link.is(kind) || link.mode == "External" {
			markSupplementIncomplete(page, fmt.Sprintf("DOCX: %s reference %s is external or unresolved", kind, relID))
			continue
		}
		target, err := targetPart(main, link.target)
		if err != nil {
			markSupplementIncomplete(page, fmt.Sprintf("DOCX: %s target: %v", kind, err))
			continue
		}
		content, err := supplementContentFor(p, target, cache)
		if err != nil {
			markSupplementIncomplete(page, fmt.Sprintf("DOCX %s: %v", kind, err))
			continue
		}
		if err := appendSupplementContent(p, page, kind, target, content, state); err != nil {
			return err
		}
		break
	}
	return nil
}

func inheritSectionReferences(p parts, main string, links map[string]relationship, sections []sectionInfo) {
	settings := false
	for _, link := range links {
		if link.is("settings") && link.mode != "External" {
			if target, err := targetPart(main, link.target); err == nil {
				if data, readErr := p.read(target, 4<<20); readErr == nil {
					settings = settingsEnableEvenOdd(data)
				}
			}
			break
		}
	}
	var headers, footers map[string]string
	for i := range sections {
		if sections[i].HeaderRefs == nil {
			sections[i].HeaderRefs = make(map[string]string)
		}
		if sections[i].FooterRefs == nil {
			sections[i].FooterRefs = make(map[string]string)
		}
		for variant, rel := range headers {
			if _, ok := sections[i].HeaderRefs[variant]; !ok {
				sections[i].HeaderRefs[variant] = rel
			}
		}
		for variant, rel := range footers {
			if _, ok := sections[i].FooterRefs[variant]; !ok {
				sections[i].FooterRefs[variant] = rel
			}
		}
		sections[i].EvenAndOdd = sections[i].EvenAndOdd || settings
		headers = sections[i].HeaderRefs
		footers = sections[i].FooterRefs
	}
}

func settingsEnableEvenOdd(data []byte) bool {
	for tok, err := range tokens(data) {
		if err != nil {
			return false
		}
		if start, ok := tok.(xml.StartElement); ok && (start.Name.Space == _word || start.Name.Space == _strictWord) && start.Name.Local == "evenAndOddHeaders" {
			return onOff(start)
		}
	}
	return false
}

func appendNoteParts(p parts, main string, links map[string]relationship, page *document.Page, refs []noteRef, cache map[string]map[string][]supplementParagraph, state *linkedState) error {
	seen := make(map[noteRef]bool, len(refs))
	for _, ref := range refs {
		if seen[ref] {
			continue
		}
		seen[ref] = true
		if ref.ID == "" || (ref.Kind != "footnote" && ref.Kind != "endnote") {
			continue
		}
		var link relationship
		for _, candidate := range links {
			if candidate.is(ref.Kind+"s") && candidate.mode != "External" {
				link = candidate
				break
			}
		}
		if link.target == "" {
			markSupplementIncomplete(page, "DOCX: "+ref.Kind+" part is unavailable")
			continue
		}
		target, err := targetPart(main, link.target)
		if err != nil {
			markSupplementIncomplete(page, "DOCX: "+ref.Kind+" target: "+err.Error())
			continue
		}
		key := ref.Kind + ":" + target
		byID := cache[key]
		if byID == nil {
			data, readErr := p.read(target, 16<<20)
			if readErr != nil {
				markSupplementIncomplete(page, "DOCX "+target+": "+readErr.Error())
				continue
			}
			byID, readErr = parseNotes(data, ref.Kind)
			if readErr != nil {
				markSupplementIncomplete(page, "DOCX "+target+": "+readErr.Error())
				continue
			}
			cache[key] = byID
		}
		content, exists := byID[ref.ID]
		if !exists {
			markSupplementIncomplete(page, fmt.Sprintf("DOCX: %s %s is absent", ref.Kind, ref.ID))
			continue
		}
		if err := appendSupplementContent(p, page, ref.Kind, target, content, state); err != nil {
			return err
		}
	}
	return nil
}

func supplementContentFor(p parts, target string, cache map[string][]supplementParagraph) ([]supplementParagraph, error) {
	if content, ok := cache[target]; ok {
		return content, nil
	}
	data, err := p.read(target, 16<<20)
	if err != nil {
		return nil, err
	}
	content, err := parseParagraphs(data)
	if err != nil {
		return nil, err
	}
	cache[target] = content
	return content, nil
}

func appendSupplementContent(p parts, page *document.Page, kind, owner string, content []supplementParagraph, state *linkedState) error {
	relsName := path.Join(path.Dir(owner), "_rels", path.Base(owner)+".rels")
	links, found := state.relationships[owner]
	if !found {
		if p[relsName] != nil {
			var err error
			links, err = p.relationships(relsName)
			if err != nil {
				return err
			}
		}
		state.relationships[owner] = links
	}
	for _, paragraph := range content {
		state.remainingItems -= 1 + len(paragraph.Images)
		if state.remainingItems < 0 {
			return errors.New("DOCX linked occurrence limit exceeded")
		}
		if paragraph.Text != "" {
			if int64(len(paragraph.Text)) > state.remainingText {
				return errors.New("DOCX linked content exceeds output limit")
			}
			state.remainingText -= int64(len(paragraph.Text))
			id := fmt.Sprintf("p%d-%s-%d", page.Number, kind, len(page.Blocks)+1)
			page.Blocks = append(page.Blocks, document.Block{Type: kind, Method: "ooxml-linked", Text: paragraph.Text, SpanIDs: []string{id}})
			page.Spans = append(page.Spans, document.Span{ID: id, Text: paragraph.Text, Source: kind, MCID: -1})
		}
		for _, ref := range paragraph.Images {
			link, ok := links[ref.ID]
			var target string
			if ok && link.is("image") && link.mode != "External" {
				target, _ = targetPart(owner, link.target)
			}
			key := linkedMediaKey{target: target, crop: ref.Transform}
			media, ok := state.media[key]
			if !ok {
				media = makeMedia("", p[target], ref.Transform, state.mediaLimit)
				state.media[key] = media
			}

			page.Images = append(page.Images, media)
			page.HasGraphics = true
			if media.Error != "" {
				page.Partial = true
				page.Warnings = append(page.Warnings, media.Error)
			}
		}
	}
	return nil
}

func markSupplementIncomplete(page *document.Page, reason string) {
	page.Partial = true
	page.GeometryIncomplete = true
	if !slices.Contains(page.Warnings, reason) {
		page.Warnings = append(page.Warnings, reason)
	}
}

// A common reader keeps visibility, text and cropping identical in headers,
// footers, footnotes and endnotes. A note ID is a local key inside its part.
func linkedParagraphs(data []byte, kind string) (map[string][]supplementParagraph, error) {
	groups := make(map[string][]supplementParagraph)
	active := kind == ""
	var key string
	var depth, note, para, run, props, text, drawing, skip int
	var hidden bool
	var content strings.Builder
	var images []supplementImage
	firstImage := 0
	var transform mediaTransform
	for tok, err := range tokens(data) {
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if skip != 0 {
				continue
			}
			word := t.Name.Space == _word || t.Name.Space == _strictWord
			if depth == 1 {
				if !word || (kind == "" && t.Name.Local != "hdr" && t.Name.Local != "ftr") || (kind != "" && t.Name.Local != kind+"s") {
					return nil, errors.New("unexpected DOCX linked-part root")
				}
			}
			if kind != "" && word && depth == 2 && t.Name.Local == kind {
				key = wordAttr(t, "id")
				note = depth
				typ := wordAttr(t, "type")
				if key == "" || key == "-1" || key == "-2" || (typ != "" && typ != "normal") {
					skip = depth
					continue
				}
				if _, ok := groups[key]; ok {
					return nil, fmt.Errorf("duplicate %s ID %s", kind, key)
				}
				groups[key] = nil
				active = true
				continue
			}
			if !active {
				continue
			}
			if word {
				switch t.Name.Local {
				case "del", "moveFrom", "rPrChange", "pPrChange":
					skip = depth
				case "p":
					para = depth
					content.Reset()
					images = nil
				case "r":
					run = depth
					hidden = false
				case "rPr":
					props = depth
				case "vanish":
					if run != 0 && props != 0 {
						hidden = onOff(t)
					}
				case "t":
					if para != 0 && run != 0 && props == 0 && !hidden {
						text = depth
					}
				case "tab", "br", "cr", "noBreakHyphen", "softHyphen":
					if para != 0 && run != 0 && props == 0 && !hidden {
						switch t.Name.Local {
						case "tab":
							content.WriteByte('\t')
						case "noBreakHyphen":
							content.WriteRune('‑')
						case "softHyphen":
							content.WriteRune('­')
						default:
							content.WriteByte('\n')
						}
					}
				case "drawing", "pict":
					if hidden || para == 0 {
						skip = depth
						continue
					}
					drawing = depth
					firstImage = len(images)
					transform = mediaTransform{}
				}
				continue
			}
			if drawing == 0 {
				continue
			}
			if isPicture(t) {
				firstImage = len(images)
				transform = mediaTransform{}
				continue
			}
			if t.Name.Space == _drawing || t.Name.Space == _strictDrawing {
				switch t.Name.Local {
				case "blip":
					images = append(images, supplementImage{ID: imageID(t, "embed"), Transform: transform})
				case "srcRect", "xfrm":
					updateMediaTransform(&transform, t)
					for i := firstImage; i < len(images); i++ {
						images[i].Transform = transform
					}
				}
			} else if t.Name.Space == _vml && t.Name.Local == "imagedata" {
				tr := transform
				updateMediaTransform(&tr, t)
				images = append(images, supplementImage{ID: imageID(t, "id"), Transform: tr})
			}
		case xml.CharData:
			if active && text != 0 && depth == text && skip == 0 {
				content.Write(t)
			}
		case xml.EndElement:
			if skip == depth {
				skip = 0
			}
			if text == depth {
				text = 0
			}
			if drawing == depth {
				drawing = 0
			}
			if props == depth {
				props = 0
			}
			if run == depth {
				run = 0
				hidden = false
			}
			if para == depth {
				body := strings.TrimSpace(content.String())
				if body != "" || len(images) > 0 {
					groups[key] = append(groups[key], supplementParagraph{Text: body, Images: images})
				}
				content.Reset()
				images = nil
				para = 0
			}
			if note == depth {
				active = false
				key = ""
				note = 0
			}
			depth--
		}
	}
	return groups, nil
}

func parseNotes(data []byte, kind string) (map[string][]supplementParagraph, error) {
	return linkedParagraphs(data, kind)
}
func parseParagraphs(data []byte) ([]supplementParagraph, error) {
	groups, err := linkedParagraphs(data, "")
	return groups[""], err
}
func onOff(t xml.StartElement) bool {
	switch strings.ToLower(wordAttr(t, "val")) {
	case "0", "off", "false":
		return false
	}
	return true
}
