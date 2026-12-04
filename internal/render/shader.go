package render

import (
	"image/color"
	"os"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/vector"
)

// compositeShaderSrc draws a pane's content texture clipped to a rounded
// rect, with a border and (when focused) a subtle inward glow near the
// border — all in one shader pass, matching the spec's "rounded
// corners, border, glow ... in one pass" (opacity and scale are handled
// by the caller's ColorScale/GeoM on the same draw call, so the whole
// composite is still a single draw per pane).
//
// The focused border is a two-colour gradient that rotates slowly
// (Hyprland's "borderangle"): the color at each point on the border is
// picked by the angle from the pane's center, offset by a
// client-driven Angle uniform that advances over time. UnfocusedColor
// and the gradient are blended by FocusAmount, so focus changes
// crossfade between a plain border and the rotating gradient rather
// than popping between them.
//
// Unfocused panes also recede: Saturation desaturates toward gray and
// Brightness dims, so the focused pane pops without needing a thicker
// border.
const compositeShaderSrc = `
//kage:unit pixels
package main

var Origin vec2
var Size vec2
var Radius float
var BorderWidth float
var UnfocusedColor vec4
var GradientColorA vec4
var GradientColorB vec4
var Angle float
var FocusAmount float
var GlowStrength float
var Brightness float
var Saturation float

// roundedBoxSDF is the standard signed-distance field for a centered
// rounded box (Inigo Quilez's formulation): negative inside, 0 on the
// edge, positive outside.
func roundedBoxSDF(p vec2, b vec2, r float) float {
	q := abs(p) - b + vec2(r, r)
	return min(max(q.x, q.y), 0.0) + length(max(q, vec2(0, 0))) - r
}

func borderColorAt(local vec2) vec4 {
	toCenter := local - Size*0.5
	theta := atan2(toCenter.y, toCenter.x) + Angle
	t := (sin(theta) + 1.0) * 0.5
	grad := mix(GradientColorA, GradientColorB, t)
	return mix(UnfocusedColor, grad, FocusAmount)
}

func Fragment(dstPos vec4, srcPos vec2, color vec4) vec4 {
	local := dstPos.xy - Origin
	d := roundedBoxSDF(local-Size*0.5, Size*0.5, Radius)

	edgeAlpha := 1.0 - smoothstep(-1.5, 0.5, d)

	base := imageSrc0At(srcPos) * color
	gray := dot(base.rgb, vec3(0.299, 0.587, 0.114))
	base.rgb = mix(vec3(gray, gray, gray), base.rgb, Saturation)
	base.rgb *= Brightness

	borderColor := borderColorAt(local)
	borderBand := smoothstep(-BorderWidth-1.0, -BorderWidth+1.0, d) * step(0.0, BorderWidth)
	result := mix(base, borderColor, borderBand)

	glowBand := (1.0 - clamp(-d/8.0, 0.0, 1.0)) * GlowStrength
	result.rgb += borderColor.rgb * glowBand * 0.35

	result *= edgeAlpha
	return result
}
`

func NewCompositeShader() (*ebiten.Shader, error) {
	return ebiten.NewShader([]byte(compositeShaderSrc))
}

// PaneDraw is everything the compositor needs to draw one pane's
// texture onto the screen at its current animated rect. Texture may be
// smaller or larger than W,H: during an animation, the spec calls for
// keeping the terminal at its old cols x rows and drawing that texture
// "anchored top-left and clipped, never stretched. Fill any extra area
// with the pane's background colour" — so Texture is drawn at its own
// native pixel size, clipped to the rounded W x H rect by the shader,
// with BackgroundColor filled underneath for any area the texture
// doesn't cover.
type PaneDraw struct {
	Texture         *ebiten.Image
	X, Y, W, H      float64
	CornerRadius    float64
	BorderWidth     float64
	UnfocusedColor  [4]float32
	GradientColorA  [4]float32
	GradientColorB  [4]float32
	Angle           float64 // radians; the border gradient's current rotation
	FocusAmount     float64 // 0 unfocused .. 1 focused, crossfades plain border -> gradient
	BackgroundColor color.Color
	GlowStrength    float64 // 0 unfocused, >0 while focused (plus any focus-pulse flare)
	Brightness      float64 // 0.9 dim for unfocused, 1.0 for focused
	Saturation      float64 // 0..1, 1 = full color, 0 = grayscale (unfocused panes recede)
	Opacity         float64 // animated fade in/out, multiplied with PaneOpacity

	// Shadow: a soft drop shadow drawn under the pane so it looks like
	// it's floating. Radius 0 disables it.
	ShadowColor   color.Color
	ShadowRadius  float64
	ShadowOffsetY float64
}

// DebugSkipShader bypasses the Kage compositor entirely and blits the
// raw pane texture with a plain DrawImage, for isolating whether a
// rendering bug is in the content texture itself or in the shader.
var DebugSkipShader = os.Getenv("BLOO_SKIP_SHADER") != ""

func DrawPane(dst *ebiten.Image, shader *ebiten.Shader, p PaneDraw) {
	if p.ShadowRadius > 0 && p.ShadowColor != nil {
		drawDropShadow(dst, p.X, p.Y, p.W, p.H, p.CornerRadius, p.ShadowColor, p.ShadowRadius, p.ShadowOffsetY, p.Opacity)
	}
	if p.BackgroundColor != nil {
		fillRoundedRect(dst, p.X, p.Y, p.W, p.H, p.CornerRadius, p.BackgroundColor, p.Opacity)
	}

	if DebugSkipShader {
		opts := &ebiten.DrawImageOptions{}
		opts.GeoM.Translate(p.X, p.Y)
		opts.ColorScale.ScaleAlpha(float32(p.Opacity))
		dst.DrawImage(p.Texture, opts)
		return
	}

	bounds := p.Texture.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	opts := &ebiten.DrawRectShaderOptions{}
	opts.GeoM.Translate(p.X, p.Y)
	opts.ColorScale.ScaleAlpha(float32(p.Opacity))
	opts.Images[0] = p.Texture
	opts.Uniforms = map[string]any{
		"Origin":         [2]float32{float32(p.X), float32(p.Y)},
		"Size":           [2]float32{float32(p.W), float32(p.H)},
		"Radius":         float32(p.CornerRadius),
		"BorderWidth":    float32(p.BorderWidth),
		"UnfocusedColor": p.UnfocusedColor,
		"GradientColorA": p.GradientColorA,
		"GradientColorB": p.GradientColorB,
		"Angle":          float32(p.Angle),
		"FocusAmount":    float32(p.FocusAmount),
		"GlowStrength":   float32(p.GlowStrength),
		"Brightness":     float32(p.Brightness),
		"Saturation":     float32(p.Saturation),
	}
	dst.DrawRectShader(w, h, shader, opts)
}

func fillRoundedRect(dst *ebiten.Image, x, y, w, h, radius float64, clr color.Color, opacity float64) {
	var cs ebiten.ColorScale
	cs.ScaleWithColor(clr)
	cs.ScaleAlpha(float32(opacity))
	path := RoundedRectPath(float32(x), float32(y), float32(w), float32(h), float32(radius))
	vector.FillPath(dst, path, &vector.FillOptions{}, &vector.DrawPathOptions{AntiAlias: true, ColorScale: cs})
}

// drawDropShadow fakes a soft blur by layering several progressively
// larger, fainter rounded-rect fills — a standard trick where a true
// Gaussian blur isn't readily available, and cheap enough to redraw
// every frame for every pane.
func drawDropShadow(dst *ebiten.Image, x, y, w, h, radius float64, shadowColor color.Color, blurRadius, offsetY, opacity float64) {
	const layers = 6
	sy := y + offsetY
	for i := layers; i >= 1; i-- {
		t := float64(i) / float64(layers)
		spread := blurRadius * t
		// Falloff tuned so the shadow is soft at the edge and doesn't
		// over-darken near the pane (layers overlap additively).
		alpha := opacity * (1 - t) * (1 - t) * 0.9
		if alpha <= 0.002 {
			continue
		}
		fillRoundedRect(dst, x-spread, sy-spread, w+2*spread, h+2*spread, radius+spread, shadowColor, alpha)
	}
}
