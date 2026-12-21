package cloudprint

import "fmt"

// RawLanguage selects a printer command language. The empty value selects PDF.
type RawLanguage string

const (
	ZPL    RawLanguage = "zpl"
	TSPL   RawLanguage = "tspl"
	CPCL   RawLanguage = "cpcl"
	ESCPOS RawLanguage = "escpos"
)

// DocumentFormat identifies the submitted document encoding.
type DocumentFormat string

const (
	PDF DocumentFormat = "pdf"
	RAW DocumentFormat = "raw"
)

func (l RawLanguage) format() (DocumentFormat, error) {
	switch l {
	case "":
		return PDF, nil
	case ZPL, TSPL, CPCL, ESCPOS:
		return RAW, nil
	default:
		return "", invalid("unsupported RAW language")
	}
}

// An explicit submission must come back with the requested document type.
func (l RawLanguage) matches(format DocumentFormat, language *RawLanguage) bool {
	if l == "" {
		return format == PDF && language == nil
	}
	return format == RAW && language != nil && *language == l
}

// PrintIntent describes the purpose of the job.
type PrintIntent string

const (
	IntentDocument      PrintIntent = "document"
	IntentShippingLabel PrintIntent = "shipping_label"
	IntentProductLabel  PrintIntent = "product_label"
	IntentInvoice       PrintIntent = "invoice"
	IntentPackingSlip   PrintIntent = "packing_slip"
	IntentA4Document    PrintIntent = "a4_document"
	IntentReceipt       PrintIntent = "receipt"
)

// ColorMode selects the color setting.
type ColorMode string

const (
	ColorDefault    ColorMode = "default"
	ColorMonochrome ColorMode = "monochrome"
	ColorFull       ColorMode = "color"
)

// DuplexMode selects single- or double-sided printing.
type DuplexMode string

const (
	DuplexDefault   DuplexMode = "default"
	DuplexSimplex   DuplexMode = "simplex"
	DuplexLongEdge  DuplexMode = "duplex_long_edge"
	DuplexShortEdge DuplexMode = "duplex_short_edge"
)

// ScaleMode selects how the document fits the page.
type ScaleMode string

const (
	ScaleNone ScaleMode = "none"
	ScaleFit  ScaleMode = "fit"
)

// Orientation selects the page orientation.
type Orientation string

const (
	OrientationDefault Orientation = "default"
	Portrait           Orientation = "portrait"
	Landscape          Orientation = "landscape"
)

func (o PrintOptions) validate() error {
	if o.Copies != 0 && (o.Copies < minCopies || o.Copies > maxCopies) {
		return invalid(fmt.Sprintf("copies must be between %d and %d or omitted", minCopies, maxCopies))
	}
	if (o.MediaWidthMM == nil) != (o.MediaHeightMM == nil) {
		return invalid("supply both media dimensions")
	}
	for _, size := range []*float64{o.MediaWidthMM, o.MediaHeightMM} {
		if size != nil && !(*size >= minMediaMM && *size <= maxMediaMM) {
			return invalid(fmt.Sprintf("media dimensions must be between %d and %d mm", minMediaMM, maxMediaMM))
		}
	}
	if o.DPI != nil && (*o.DPI < minDPI || *o.DPI > maxDPI) {
		return invalid(fmt.Sprintf("DPI must be between %d and %d", minDPI, maxDPI))
	}
	for _, offset := range []float64{o.OffsetXMM, o.OffsetYMM} {
		if !(offset >= minOffsetMM && offset <= maxOffsetMM) {
			return invalid(fmt.Sprintf("offsets must be between %d and %d mm", minOffsetMM, maxOffsetMM))
		}
	}
	for _, margin := range []float64{o.MarginTopMM, o.MarginRightMM, o.MarginBottomMM, o.MarginLeftMM} {
		if !(margin >= minMarginMM && margin <= maxMarginMM) {
			return invalid(fmt.Sprintf("margins must be between %d and %d mm", minMarginMM, maxMarginMM))
		}
	}
	switch o.Intent {
	case "", IntentDocument, IntentShippingLabel, IntentProductLabel, IntentInvoice, IntentPackingSlip, IntentA4Document, IntentReceipt:
	default:
		return invalid("invalid print intent")
	}
	switch o.DuplexMode {
	case "", DuplexDefault, DuplexSimplex, DuplexLongEdge, DuplexShortEdge:
	default:
		return invalid("invalid duplex mode")
	}
	switch o.ColorMode {
	case "", ColorDefault, ColorMonochrome, ColorFull:
	default:
		return invalid("invalid color mode")
	}
	switch o.ScaleMode {
	case "", ScaleNone, ScaleFit:
	default:
		return invalid("invalid scale mode")
	}
	switch o.Orientation {
	case "", OrientationDefault, Portrait, Landscape:
	default:
		return invalid("invalid orientation")
	}
	return nil
}
