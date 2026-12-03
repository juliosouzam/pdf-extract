package docx

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/draw"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"math"
	"strings"

	"github.com/juliosouzam/pdf-extract/internal/document"
)

const (
	maxMediaPixels    = 24_000_000
	defaultMediaBytes = 128 << 20
)

// mediaTransform describes the visible transformation recorded for a DOCX
// drawing. Crop values are fractions removed from each edge. Rotation is
// clockwise and only quarter turns are materialized.
type mediaTransform struct {
	Left, Top, Right, Bottom float64
	Rotation                 float64
	FlipH, FlipV             bool
	Unsupported              bool
}

// makeMedia creates a lazy occurrence for a ZIP media part. Metadata is read
// from the image header, while image bytes are read and verified only when
// Open is called. Every Open obtains an independent ZIP reader.
func makeMedia(id string, file *zip.File, transform mediaTransform, maxDecoded int64) document.Image {
	media := mediaTypeForFile(file)
	if file == nil {
		return unavailableMedia(id, media, "DOCX image part is missing")
	}
	limit := normalizeMediaLimit(maxDecoded)
	if file.UncompressedSize64 > uint64(limit) {
		return unavailableMedia(id, media, fmt.Sprintf("DOCX image exceeds %d bytes", limit))
	}
	config, format, err := mediaConfig(file, limit)
	if err != nil {
		return unavailableMedia(id, media, err.Error())
	}
	media = mediaType(format)
	if !validImageConfig(config, limit, int64(file.UncompressedSize64)) {
		return unavailableMedia(id, media, "DOCX image dimensions exceed limits")
	}
	if err := validateTransform(transform); err != nil {
		return unavailableMediaWithDimensions(id, media, config.Width, config.Height, err.Error())
	}
	if transform.Unsupported {
		return unavailableMediaWithDimensions(id, media, config.Width, config.Height, "DOCX image transform is not supported")
	}
	identity := transformIdentity(transform)
	width, height := transformedDimensions(config.Width, config.Height, transform)
	if width < 1 || height < 1 || int64(width)*int64(height) > maxMediaPixels {
		return unavailableMedia(id, media, "DOCX image transform produces dimensions outside limits")
	}
	open := func() (io.ReadCloser, error) {
		data, err := readMedia(file, limit)
		if err != nil {
			return nil, err
		}
		if err := validateOpenBudget(int64(len(data)), config.Width, config.Height, transform, limit); err != nil {
			return nil, err
		}
		if identity {
			if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
				return nil, fmt.Errorf("decode DOCX image: %w", err)
			}
			return io.NopCloser(bytes.NewReader(data)), nil
		}
		if strings.EqualFold(format, "gif") {
			animated, err := gifHasMultipleFrames(data)
			if err != nil {
				return nil, fmt.Errorf("decode DOCX GIF: %w", err)
			}
			if animated {
				return nil, errors.New("transformed animated DOCX GIF is unsupported")
			}
		}
		img, _, err := image.Decode(bytes.NewReader(data))
		if err != nil {
			return nil, fmt.Errorf("decode DOCX image: %w", err)
		}
		img, err = transformImage(img, transform, limit)
		if err != nil {
			return nil, err
		}
		outputBudget := limit - int64(len(data)) - int64(config.Width)*int64(config.Height)*8 - int64(width)*int64(height)*4
		if outputBudget < 1 {
			return nil, errors.New("transformed DOCX image exceeds decoded byte budget")
		}
		encoded := &boundedBuffer{limit: outputBudget}
		if err := png.Encode(encoded, img); err != nil {
			return nil, fmt.Errorf("encode transformed DOCX image: %w", err)
		}
		return io.NopCloser(bytes.NewReader(encoded.Bytes())), nil
	}
	result := document.NewImage(id, media, width, height, open)
	if !identity {
		result.MediaType = "image/png"
	}
	return result
}

func normalizeMediaLimit(limit int64) int64 {
	if limit <= 0 {
		return defaultMediaBytes
	}
	if limit > defaultMediaBytes {
		return defaultMediaBytes
	}
	return limit
}

func mediaTypeForFile(file *zip.File) string {
	if file == nil {
		return "application/octet-stream"
	}
	return mediaTypeForTarget(file.Name)
}

func mediaType(format string) string {
	switch strings.ToLower(format) {
	case "jpeg", "jpg":
		return "image/jpeg"
	case "png":
		return "image/png"
	case "gif":
		return "image/gif"
	default:
		return "application/octet-stream"
	}
}

func mediaConfig(file *zip.File, limit int64) (image.Config, string, error) {
	r, err := file.Open()
	if err != nil {
		return image.Config{}, "", fmt.Errorf("open DOCX image: %w", err)
	}
	// A malformed header must not make Load inflate an unbounded ZIP entry.
	headerLimit := min(limit, int64(8<<20))
	config, format, decodeErr := image.DecodeConfig(io.LimitReader(r, headerLimit))
	closeErr := r.Close()
	if decodeErr != nil {
		return image.Config{}, "", fmt.Errorf("decode DOCX image header: %w", decodeErr)
	}
	if closeErr != nil {
		return image.Config{}, "", fmt.Errorf("close DOCX image: %w", closeErr)
	}
	return config, format, nil
}

func validImageConfig(config image.Config, limit, sourceBytes int64) bool {
	if config.Width < 1 || config.Height < 1 || config.Width > 12000 || config.Height > 12000 {
		return false
	}
	pixels := int64(config.Width) * int64(config.Height)
	remaining := limit - sourceBytes
	return remaining > 0 && pixels <= maxMediaPixels && pixels <= remaining/8
}

func validateOpenBudget(sourceBytes int64, width, height int, transform mediaTransform, limit int64) error {
	pixels := int64(width) * int64(height)
	if pixels < 1 || pixels > maxMediaPixels {
		return errors.New("DOCX image dimensions exceed limits")
	}
	remaining := limit - sourceBytes
	if remaining <= 0 || pixels > remaining/8 {
		return errors.New("DOCX image exceeds decoded byte budget")
	}
	transformedWidth, transformedHeight := transformedDimensions(width, height, transform)
	transformedPixels := int64(transformedWidth) * int64(transformedHeight)
	if !transformIdentity(transform) && (transformedPixels < 1 || transformedPixels > (remaining-pixels*8)/8) {
		return errors.New("transformed DOCX image exceeds decoded byte budget")
	}
	return nil
}

type boundedBuffer struct {
	bytes.Buffer
	limit int64
}

func (b *boundedBuffer) Write(data []byte) (int, error) {
	if int64(len(data)) > b.limit-int64(b.Len()) {
		return 0, io.ErrShortBuffer
	}
	return b.Buffer.Write(data)
}

func validateTransform(transform mediaTransform) error {
	values := []float64{transform.Left, transform.Top, transform.Right, transform.Bottom, transform.Rotation}
	for _, value := range values {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return errors.New("DOCX image transform contains a non-finite value")
		}
	}
	if transform.Left < 0 || transform.Top < 0 || transform.Right < 0 || transform.Bottom < 0 ||
		transform.Left+transform.Right >= 1 || transform.Top+transform.Bottom >= 1 {
		return errors.New("DOCX image crop is outside limits")
	}
	turn := math.Mod(transform.Rotation, 360)
	if turn < 0 {
		turn += 360
	}
	if math.Abs(turn-math.Round(turn/90)*90) > 1e-9 {
		return errors.New("DOCX image rotation must be a quarter turn")
	}
	return nil
}

func transformIdentity(transform mediaTransform) bool {
	turn := math.Mod(transform.Rotation, 360)
	return transform.Left == 0 && transform.Top == 0 && transform.Right == 0 && transform.Bottom == 0 &&
		!transform.FlipH && !transform.FlipV && (turn == 0 || turn == 360) && !transform.Unsupported
}

func transformedDimensions(width, height int, transform mediaTransform) (int, int) {
	left := int(math.Floor(float64(width) * transform.Left))
	top := int(math.Floor(float64(height) * transform.Top))
	right := int(math.Ceil(float64(width) * (1 - transform.Right)))
	bottom := int(math.Ceil(float64(height) * (1 - transform.Bottom)))
	cropWidth := max(1, right-left)
	cropHeight := max(1, bottom-top)
	turn := normalizedTurn(transform.Rotation)
	if turn == 90 || turn == 270 {
		return cropHeight, cropWidth
	}
	return cropWidth, cropHeight
}

func normalizedTurn(rotation float64) int {
	turn := math.Mod(rotation, 360)
	if turn < 0 {
		turn += 360
	}
	return int(math.Round(turn/90)*90) % 360
}

func readMedia(file *zip.File, limit int64) ([]byte, error) {
	if file == nil {
		return nil, errors.New("DOCX image part is missing")
	}
	if file.UncompressedSize64 > uint64(limit) {
		return nil, fmt.Errorf("DOCX image exceeds %d bytes", limit)
	}
	r, err := file.Open()
	if err != nil {
		return nil, fmt.Errorf("open DOCX image: %w", err)
	}
	defer func() { _ = r.Close() }()
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read DOCX image: %w", err)
	}
	if int64(len(data)) > limit || uint64(len(data)) != file.UncompressedSize64 {
		return nil, errors.New("DOCX image expanded size is inconsistent")
	}
	return data, nil
}

func gifHasMultipleFrames(data []byte) (bool, error) {
	if len(data) < 13 || (string(data[:6]) != "GIF87a" && string(data[:6]) != "GIF89a") {
		return false, errors.New("invalid GIF header")
	}
	pos := 6
	width, ok := gifUint16(data, &pos)
	if !ok {
		return false, errors.New("truncated GIF logical screen")
	}
	height, ok := gifUint16(data, &pos)
	if !ok || width == 0 || height == 0 {
		return false, errors.New("invalid GIF logical screen")
	}
	packed, ok := gifByte(data, &pos)
	if !ok {
		return false, errors.New("truncated GIF logical screen")
	}
	if _, ok := gifByte(data, &pos); !ok {
		return false, errors.New("truncated GIF background")
	}
	if _, ok := gifByte(data, &pos); !ok {
		return false, errors.New("truncated GIF aspect ratio")
	}
	if packed&0x80 != 0 {
		if err := gifSkip(data, &pos, 3*(1<<((packed&7)+1))); err != nil {
			return false, err
		}
	}
	frames := 0
	for pos < len(data) {
		marker, ok := gifByte(data, &pos)
		if !ok {
			break
		}
		switch marker {
		case 0x3b:
			return frames > 1, nil
		case 0x21:
			if _, ok := gifByte(data, &pos); !ok {
				return false, errors.New("truncated GIF extension")
			}
			if err := gifSkipSubBlocks(data, &pos); err != nil {
				return false, err
			}
		case 0x2c:
			if err := gifSkip(data, &pos, 8); err != nil {
				return false, err
			}
			framePacked, ok := gifByte(data, &pos)
			if !ok {
				return false, errors.New("truncated GIF image descriptor")
			}
			if framePacked&0x80 != 0 {
				if err := gifSkip(data, &pos, 3*(1<<((framePacked&7)+1))); err != nil {
					return false, err
				}
			}
			if _, ok := gifByte(data, &pos); !ok {
				return false, errors.New("truncated GIF image data")
			}
			if err := gifSkipSubBlocks(data, &pos); err != nil {
				return false, err
			}
			frames++
			if frames > 1 {
				return true, nil
			}
		default:
			return false, fmt.Errorf("unsupported GIF block 0x%02x", marker)
		}
	}
	return false, errors.New("GIF is missing its trailer")
}

func gifByte(data []byte, pos *int) (byte, bool) {
	if *pos >= len(data) {
		return 0, false
	}
	value := data[*pos]
	*pos = *pos + 1
	return value, true
}

func gifUint16(data []byte, pos *int) (uint16, bool) {
	first, ok := gifByte(data, pos)
	if !ok {
		return 0, false
	}
	second, ok := gifByte(data, pos)
	if !ok {
		return 0, false
	}
	return uint16(first) | uint16(second)<<8, true
}

func gifSkip(data []byte, pos *int, count int) error {
	if count < 0 || count > len(data)-*pos {
		return errors.New("truncated GIF color table")
	}
	*pos += count
	return nil
}

func gifSkipSubBlocks(data []byte, pos *int) error {
	for {
		count, ok := gifByte(data, pos)
		if !ok {
			return errors.New("truncated GIF sub-block")
		}
		if count == 0 {
			return nil
		}
		if err := gifSkip(data, pos, int(count)); err != nil {
			return errors.New("truncated GIF sub-block data")
		}
	}
}

func transformImage(src image.Image, transform mediaTransform, limit int64) (image.Image, error) {
	bounds := src.Bounds()
	left := int(math.Floor(float64(bounds.Dx()) * transform.Left))
	top := int(math.Floor(float64(bounds.Dy()) * transform.Top))
	right := int(math.Ceil(float64(bounds.Dx()) * (1 - transform.Right)))
	bottom := int(math.Ceil(float64(bounds.Dy()) * (1 - transform.Bottom)))
	left = max(0, min(left, bounds.Dx()-1))
	top = max(0, min(top, bounds.Dy()-1))
	right = max(left+1, min(right, bounds.Dx()))
	bottom = max(top+1, min(bottom, bounds.Dy()))
	width, height := right-left, bottom-top
	if int64(width)*int64(height) > maxMediaPixels || int64(width)*int64(height) > limit/8 {
		return nil, errors.New("transformed DOCX image exceeds pixel limits")
	}
	current := image.NewNRGBA(image.Rect(0, 0, width, height))
	draw.Draw(current, current.Bounds(), src, image.Point{X: bounds.Min.X + left, Y: bounds.Min.Y + top}, draw.Src)
	turn := normalizedTurn(transform.Rotation)
	if !transform.FlipH && !transform.FlipV && turn == 0 {
		return current, nil
	}
	outputWidth, outputHeight := width, height
	if turn == 90 || turn == 270 {
		outputWidth, outputHeight = height, width
	}
	result := image.NewNRGBA(image.Rect(0, 0, outputWidth, outputHeight))
	for y := 0; y < outputHeight; y++ {
		for x := 0; x < outputWidth; x++ {
			sx, sy := x, y
			switch turn {
			case 90:
				sx, sy = y, height-1-x
			case 180:
				sx, sy = width-1-x, height-1-y
			case 270:
				sx, sy = width-1-y, x
			}
			if transform.FlipH {
				sx = width - 1 - sx
			}
			if transform.FlipV {
				sy = height - 1 - sy
			}
			result.SetNRGBA(x, y, current.NRGBAAt(sx, sy))
		}
	}
	return result, nil
}

func unavailableMedia(id, media, reason string) document.Image {
	return unavailableMediaWithDimensions(id, media, 0, 0, reason)
}

func unavailableMediaWithDimensions(id, media string, width, height int, reason string) document.Image {
	image := document.NewImage(id, media, width, height, nil)
	image.Error = reason
	return image
}
