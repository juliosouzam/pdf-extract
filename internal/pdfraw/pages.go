package pdfraw

import (
	"errors"
	"fmt"
	"math"
)

type pageAttributes struct {
	media, crop       [4]float64
	hasMedia, hasCrop bool
	rotate            int
	resources         Dict
}

// Pages traverses the catalog's page tree in /Kids order. Resource dictionaries,
// boxes and rotation are inherited per ISO 32000-1. Resource and content
// objects are read-only views of the document.
func (d *Document) Pages() ([]Page, error) {
	v, err := d.Resolve(d.trailer["Root"])
	if err != nil {
		return nil, err
	}
	catalog := AsDict(v)
	if catalog == nil {
		return nil, errors.New("PDF /Root is not a catalog dictionary")
	}
	if catalog["Pages"] == nil {
		return nil, errors.New("PDF catalog has no /Pages tree")
	}
	pages := make([]Page, 0)
	active := make(map[Ref]bool)
	nodes := 0
	var walk func(Value, pageAttributes, int) error
	walk = func(node Value, inherit pageAttributes, depth int) error {
		if depth > _maxNesting {
			return fmt.Errorf("%w: page tree depth", ErrLimit)
		}
		nodes++
		if nodes > d.opts.MaxObjects {
			return fmt.Errorf("%w: page tree nodes", ErrLimit)
		}
		if ref, ok := node.(Ref); ok {
			if active[ref] {
				return errors.New("cycle in PDF /Pages tree")
			}
			active[ref] = true
			defer delete(active, ref)
		}
		value, err := d.Resolve(node)
		if err != nil {
			return err
		}
		dict := AsDict(value)
		if dict == nil {
			return errors.New("page node is not a dictionary")
		}
		if dict["MediaBox"] != nil {
			inherit.media, err = d.box(dict["MediaBox"])
			if err != nil {
				return fmt.Errorf("/MediaBox: %w", err)
			}
			inherit.hasMedia = true
		}
		if dict["CropBox"] != nil {
			inherit.crop, err = d.box(dict["CropBox"])
			if err != nil {
				return fmt.Errorf("/CropBox: %w", err)
			}
			inherit.hasCrop = true
		}
		if dict["Rotate"] != nil {
			v, err := d.Resolve(dict["Rotate"])
			if err != nil {
				return err
			}
			angle, err := integer(v)
			if err != nil || angle%90 != 0 {
				return errors.New("page /Rotate must be an integer multiple of 90")
			}
			inherit.rotate = (angle%360 + 360) % 360
		}
		if dict["Resources"] != nil {
			r, err := d.Resolve(dict["Resources"])
			if err != nil {
				return err
			}
			inherit.resources = AsDict(r)
			if inherit.resources == nil {
				return errors.New("page /Resources is not a dictionary")
			}
		}
		switch AsName(dict["Type"]) {
		case "Pages":
			kids, err := d.Resolve(dict["Kids"])
			if err != nil {
				return err
			}
			a, ok := kids.(Array)
			if !ok {
				return errors.New("/Pages /Kids is not an array")
			}
			for _, kid := range a {
				if err := walk(kid, inherit, depth+1); err != nil {
					return err
				}
			}
		case "Page":
			if !inherit.hasMedia {
				return errors.New("page has no inherited /MediaBox")
			}
			if !inherit.hasCrop {
				inherit.crop = inherit.media
			}
			// The effective visible page rectangle is their intersection.
			crop := inherit.crop
			crop[0] = math.Max(crop[0], inherit.media[0])
			crop[1] = math.Max(crop[1], inherit.media[1])
			crop[2] = math.Min(crop[2], inherit.media[2])
			crop[3] = math.Min(crop[3], inherit.media[3])
			if crop[2] <= crop[0] || crop[3] <= crop[1] {
				return errors.New("page /CropBox does not intersect /MediaBox")
			}
			pages = append(
				pages,
				Page{
					Number:    len(pages) + 1,
					Dict:      dict,
					Resources: inherit.resources,
					MediaBox:  inherit.media,
					CropBox:   crop,
					Rotate:    inherit.rotate,
					Contents:  dict["Contents"],
				},
			)
		default:
			return fmt.Errorf("invalid page-tree node /Type /%s", AsName(dict["Type"]))
		}
		return nil
	}
	if err := walk(catalog["Pages"], pageAttributes{}, 0); err != nil {
		return nil, err
	}
	if len(pages) == 0 {
		return nil, errors.New("PDF contains no pages")
	}
	return pages, nil
}

func (d *Document) box(raw Value) ([4]float64, error) {
	var result [4]float64
	v, err := d.Resolve(raw)
	if err != nil {
		return result, err
	}
	a := AsArray(v)
	if len(a) != 4 {
		return result, errors.New("box must contain four numbers")
	}
	for i, n := range a {
		n, err = d.Resolve(n)
		if err != nil {
			return result, err
		}
		f, ok := n.(float64)
		if !ok || math.IsNaN(f) || math.IsInf(f, 0) || math.Abs(f) > 1e8 {
			return result, errors.New("invalid page coordinate")
		}
		result[i] = f
	}
	if result[0] > result[2] {
		result[0], result[2] = result[2], result[0]
	}
	if result[1] > result[3] {
		result[1], result[3] = result[3], result[1]
	}
	if result[0] == result[2] || result[1] == result[3] {
		return result, errors.New("page box has zero area")
	}
	return result, nil
}
