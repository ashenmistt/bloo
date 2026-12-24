package render

import (
	"image/color"
	"os"

	"github.com/hajimehoshi/ebiten/v2"
)

// Compositing is split into three passes, each sized to exactly what it
// needs rather than forcing one draw call to serve two masters:
//
//  1. shadowShaderSrc: a soft drop shadow, texture-independent, sized to
//     the pane rect plus shadow margin.
//  2. frameShaderSrc: background fill + border ring + glow, also
//     texture-independent, always sized to the pane's CURRENT live W,H.
//     Because it never touches the content texture, it's never
//     constrained by the texture's (possibly stale, mid-animation)
//     pixel size — which is what the previous single-shader design got
//     wrong: DrawRectShader's (width,height) must exactly equal its
//     source image's size, so a shader needing to sample the texture
//     could only ever cover the texture's own bounds, leaving the
//     border/glow chopped off whenever the pane's animated rect grew
//     past the old texture size.
//  3. contentShaderSrc: samples the pane's content texture, sized to
//     the texture's own bounds (satisfying that same constraint) and
//     clipped to whichever is smaller of the texture's own size or the
//     pane's current size, inset by the border width so content never
//     draws over the border ring drawn in pass 2.
const shadowShaderSrc = `
//kage:unit pixels
package main

var Origin vec2   // the pane's own top-left (not this draw call's, which is padded by Margin)
var PaneSize vec2 // the pane's own W,H
var Radius float
var Margin float // how far the shadow extends past the pane's edge, and its falloff distance
var ShadowColor vec4

func roundedBoxSDF(p vec2, b vec2, r float) float {
	q := abs(p) - b + vec2(r, r)
	return min(max(q.x, q.y), 0.0) + length(max(q, vec2(0, 0))) - r
}

func Fragment(dstPos vec4, srcPos vec2, color vec4) vec4 {
	local := dstPos.xy - Origin
	d := roundedBoxSDF(local-PaneSize*0.5, PaneSize*0.5, Radius)
	// d <= 0 inside the pane's own rect (normally covered by the frame
	// pass drawn on top anyway); fades from solid at the pane's edge
	// (d=0) to transparent at d=Margin, approximating a blur without
	// one.
	alpha := 1.0 - smoothstep(0.0, Margin, d)
	return ShadowColor * alpha
}
`

// frameShaderSrc draws the pane's background, its border (a two-colour
// gradient that rotates slowly when focused — Hyprland's "borderangle"
// — crossfaded with the plain unfocused color), and a glow near the
// border when focused. Always sized to the pane's live rect.
const frameShaderSrc = `
//kage:unit pixels
package main

var Origin vec2
var Size vec2
var Radius float
var BorderWidth float
var BackgroundColor vec4
var UnfocusedColor vec4
var GradientColorA vec4
var GradientColorB vec4
var Angle float
var FocusAmount float
var GlowStrength float
// DeviceScale is the current Retina device scale factor (1 on a
// standard-DPI display, 2 on most Retina displays). Every pixel-space
// constant below (the edge AA band, the border's soft-clamp bounds, the
// glow falloff distance) was tuned at a 1x reference scale; everything
// Bloo renders is now native physical pixels (see atlas.go and
// Client.rescale), so these must scale up too or they'd look
// proportionally thinner/tighter at higher device scales.
var DeviceScale float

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

	edgeAlpha := 1.0 - smoothstep(-DeviceScale, 0.0, d)

	borderColor := borderColorAt(local)
	// Band width is proportional to BorderWidth (clamped) rather than a
	// fixed 2px, so a 1px border reads crisp instead of blurry.
	soft := clamp(BorderWidth*0.5, 0.4*DeviceScale, 1.0*DeviceScale)
	borderBand := smoothstep(-BorderWidth-soft, -BorderWidth+soft, d) * step(0.0, BorderWidth)

	result := BackgroundColor
	result = mix(result, borderColor, borderBand)

	glowBand := (1.0 - clamp(-d/(8.0*DeviceScale), 0.0, 1.0)) * GlowStrength
	// mix (not +=) keeps this a safe premultiplied-alpha color: it can
	// never exceed either input, unlike an unclamped additive blend.
	result.rgb = mix(result.rgb, borderColor.rgb, glowBand*0.5)

	result *= edgeAlpha
	return result
}
`

// contentShaderSrc draws the pane's content texture, clipped to
// whichever is smaller of the texture's own bounds or the pane's
// current rect (inset by the border width so content never overlaps
// the border ring drawn by frameShaderSrc), anchored top-left — "never
// stretched" per spec.
const contentShaderSrc = `
//kage:unit pixels
package main

var Origin vec2
var ClipSize vec2
var Radius float
var Brightness float
var Saturation float
var DeviceScale float

func roundedBoxSDF(p vec2, b vec2, r float) float {
	q := abs(p) - b + vec2(r, r)
	return min(max(q.x, q.y), 0.0) + length(max(q, vec2(0, 0))) - r
}

func Fragment(dstPos vec4, srcPos vec2, color vec4) vec4 {
	local := dstPos.xy - Origin
	d := roundedBoxSDF(local-ClipSize*0.5, ClipSize*0.5, Radius)
	edgeAlpha := 1.0 - smoothstep(-DeviceScale, 0.0, d)

	base := imageSrc0At(srcPos) * color
	gray := dot(base.rgb, vec3(0.299, 0.587, 0.114))
	base.rgb = mix(vec3(gray, gray, gray), base.rgb, Saturation)
	base.rgb *= Brightness

	base *= edgeAlpha
	return base
}
`

func NewShadowShader() (*ebiten.Shader, error)  { return ebiten.NewShader([]byte(shadowShaderSrc)) }
func NewFrameShader() (*ebiten.Shader, error)   { return ebiten.NewShader([]byte(frameShaderSrc)) }
func NewContentShader() (*ebiten.Shader, error) { return ebiten.NewShader([]byte(contentShaderSrc)) }

// Shaders bundles the three compositor passes, compiled once at
// startup and reused for every pane every frame.
type Shaders struct {
	Shadow  *ebiten.Shader
	Frame   *ebiten.Shader
	Content *ebiten.Shader
}

func NewShaders() (*Shaders, error) {
	shadow, err := NewShadowShader()
	if err != nil {
		return nil, err
	}
	frame, err := NewFrameShader()
	if err != nil {
		return nil, err
	}
	content, err := NewContentShader()
	if err != nil {
		return nil, err
	}
	return &Shaders{Shadow: shadow, Frame: frame, Content: content}, nil
}

// PaneDraw is everything the compositor needs to draw one pane's
// texture onto the screen at its current animated rect. Texture may be
// smaller or larger than W,H: during an animation, the spec calls for
// keeping the terminal at its old cols x rows and drawing that texture
// "anchored top-left and clipped, never stretched. Fill any extra area
// with the pane's background colour."
type PaneDraw struct {
	Texture         *ebiten.Image
	X, Y, W, H      float64
	CornerRadius    float64
	BorderWidth     float64
	BackgroundColor color.Color
	UnfocusedColor  [4]float32
	GradientColorA  [4]float32
	GradientColorB  [4]float32
	Angle           float64 // radians; the border gradient's current rotation
	FocusAmount     float64 // 0 unfocused .. 1 focused, crossfades plain border -> gradient
	GlowStrength    float64 // 0 unfocused, >0 while focused (plus any focus-pulse flare)
	Brightness      float64 // 0.9 dim for unfocused, 1.0 for focused
	Saturation      float64 // 0..1, 1 = full color, 0 = grayscale (unfocused panes recede)
	Opacity         float64 // animated fade in/out, multiplied with PaneOpacity

	// DeviceScale is the current Retina device scale factor, used by
	// both shaders to scale their hardcoded pixel-space AA/falloff
	// constants (see frameShaderSrc/contentShaderSrc). Defaults to 1 if
	// left zero (e.g. a caller that doesn't care about Retina, like a
	// test), rather than silently rendering with zero antialiasing.
	DeviceScale float64

	// Shadow: a soft drop shadow drawn under the pane so it looks like
	// it's floating. Radius 0 disables it.
	ShadowColor   color.Color
	ShadowRadius  float64
	ShadowOffsetY float64
}

// DebugSkipShader bypasses the Kage content shader and blits the raw
// pane texture with a plain DrawImage, for isolating whether a
// rendering bug is in the content texture itself or in the shader. The
// background/border/shadow passes still run normally.
var DebugSkipShader = os.Getenv("BLOO_SKIP_SHADER") != ""

// DrawPane draws one pane's frame (background/border/glow) and content
// passes. It deliberately does NOT draw the pane's shadow — see
// DrawPaneShadow and its own doc comment for why that has to be a
// separate, workspace-wide pass rather than part of this per-pane call.
func DrawPane(dst *ebiten.Image, shaders *Shaders, p PaneDraw) {
	alpha := float32(p.Opacity)
	if p.DeviceScale <= 0 {
		p.DeviceScale = 1
	}

	drawFramePass(dst, shaders.Frame, p, alpha)

	bounds := p.Texture.Bounds()
	tw, th := float64(bounds.Dx()), float64(bounds.Dy())
	clipW, clipH := min(tw, p.W), min(th, p.H)
	// Inset the content's clip by the border width so it never draws
	// over the border ring painted in the frame pass.
	inset := p.BorderWidth
	if inset*2 >= clipW || inset*2 >= clipH {
		inset = 0
	}
	clipW -= 2 * inset
	clipH -= 2 * inset

	if DebugSkipShader {
		opts := &ebiten.DrawImageOptions{}
		opts.GeoM.Translate(p.X, p.Y)
		opts.ColorScale.ScaleAlpha(alpha)
		dst.DrawImage(p.Texture, opts)
		return
	}

	w, h := bounds.Dx(), bounds.Dy()
	opts := &ebiten.DrawRectShaderOptions{}
	opts.GeoM.Translate(p.X, p.Y)
	opts.ColorScale.ScaleAlpha(alpha)
	opts.Images[0] = p.Texture
	opts.Uniforms = map[string]any{
		"Origin":      [2]float32{float32(p.X + inset), float32(p.Y + inset)},
		"ClipSize":    [2]float32{float32(clipW), float32(clipH)},
		"Radius":      float32(max(p.CornerRadius-inset, 0)),
		"Brightness":  float32(p.Brightness),
		"Saturation":  float32(p.Saturation),
		"DeviceScale": float32(p.DeviceScale),
	}
	dst.DrawRectShader(w, h, shaders.Content, opts)
}

func drawFramePass(dst *ebiten.Image, shader *ebiten.Shader, p PaneDraw, alpha float32) {
	w, h := int(p.W), int(p.H)
	if w < 1 || h < 1 {
		return
	}
	var bg [4]float32
	if p.BackgroundColor != nil {
		bg = colorToFloats(p.BackgroundColor)
	}
	opts := &ebiten.DrawRectShaderOptions{}
	opts.GeoM.Translate(p.X, p.Y)
	opts.ColorScale.ScaleAlpha(alpha)
	opts.Uniforms = map[string]any{
		"Origin":          [2]float32{float32(p.X), float32(p.Y)},
		"Size":            [2]float32{float32(p.W), float32(p.H)},
		"Radius":          float32(p.CornerRadius),
		"BorderWidth":     float32(p.BorderWidth),
		"BackgroundColor": bg,
		"UnfocusedColor":  p.UnfocusedColor,
		"GradientColorA":  p.GradientColorA,
		"GradientColorB":  p.GradientColorB,
		"Angle":           float32(p.Angle),
		"FocusAmount":     float32(p.FocusAmount),
		"GlowStrength":    float32(p.GlowStrength),
		"DeviceScale":     float32(p.DeviceScale),
	}
	dst.DrawRectShader(w, h, shader, opts)
}

// DrawPaneShadow draws just one pane's drop shadow. It is deliberately
// NOT called from DrawPane: a workspace has one shadow-colored pane per
// pane, each extending past its own rect by ShadowRadius (into the gaps
// between panes), and the caller is expected to draw every visible
// pane's shadow — across the WHOLE workspace — before drawing any
// pane's body (DrawPane). Per-pane interleaving (shadow+body, then next
// pane's shadow+body, ...) lets a later pane's shadow land on top of an
// earlier pane's already-painted, fully opaque body, darkening it; a
// single shadows-then-bodies pass order fixes that regardless of
// iteration order, since every body is painted (opaque, by default)
// strictly after every shadow.
//
// blend controls how this shadow composites with whatever's already in
// dst. Pass nil for ordinary alpha-over (fine for a single pane drawn
// directly to the screen). When accumulating more than one pane's
// shadow into a shared scratch layer before compositing it once (so two
// panes' shadows overlapping in the gap between them don't stack darker
// than either shadow alone — ordinary alpha-over blending would
// compound them), pass a Blend with BlendOperationRGB/Alpha set to
// BlendOperationMax: since every shadow here is pure black at varying
// alpha, c_out = max(c_dst, c_src) stays 0 regardless (black has no RGB
// to compare), while α_out = max(α_dst, α_src) takes whichever pane's
// shadow is strongest at that pixel instead of adding them together.
func DrawPaneShadow(dst *ebiten.Image, shader *ebiten.Shader, p PaneDraw, blend *ebiten.Blend) {
	if p.ShadowRadius <= 0 || p.ShadowColor == nil {
		return
	}
	alpha := float32(p.Opacity)
	margin := p.ShadowRadius
	w, h := int(p.W+2*margin), int(p.H+2*margin+p.ShadowOffsetY)
	if w < 1 || h < 1 {
		return
	}
	// The draw rect is padded by Margin on all sides so the shadow has
	// room to extend past the pane's own edge, but Origin/PaneSize are
	// absolute screen coordinates describing the pane's own rect
	// (offset down by ShadowOffsetY so the shadow sits under the pane),
	// exactly like the frame/content passes — dstPos in the shader is
	// always the true absolute screen position, regardless of where
	// this draw call's own padded quad starts.
	x, y := p.X-margin, p.Y-margin
	opts := &ebiten.DrawRectShaderOptions{}
	opts.GeoM.Translate(x, y)
	opts.ColorScale.ScaleAlpha(alpha)
	if blend != nil {
		opts.Blend = *blend
	}
	opts.Uniforms = map[string]any{
		"Origin":      [2]float32{float32(p.X), float32(p.Y + p.ShadowOffsetY)},
		"PaneSize":    [2]float32{float32(p.W), float32(p.H)},
		"Radius":      float32(p.CornerRadius),
		"Margin":      float32(margin),
		"ShadowColor": colorToFloatsAlpha(p.ShadowColor, 0.9),
	}
	dst.DrawRectShader(w, h, shader, opts)
}

// BlendMax is a blend where both the RGB and alpha operations take the
// max of source and destination — see DrawPaneShadow's doc comment for
// why accumulating shadows needs this instead of ordinary alpha-over.
// Both factors must be BlendFactorOne: Ebitengine's zero-value
// BlendFactorDefault resolves the destination factor to
// BlendFactorOneMinusSourceAlpha (the default alpha-over blend), which
// would silently scale dst down by (1-srcAlpha) before the max — making
// this order-dependent and able to undershoot the true max whenever a
// weaker shadow is drawn over an already-stronger one (e.g. dst=0.9,
// src=0.1 would compute max(0.1, 0.9*0.9)=0.81, not 0.9). With both
// factors at One, the result is the textbook commutative,
// order-independent max(src, dst).
var BlendMax = ebiten.Blend{
	BlendFactorSourceRGB:        ebiten.BlendFactorOne,
	BlendFactorSourceAlpha:      ebiten.BlendFactorOne,
	BlendFactorDestinationRGB:   ebiten.BlendFactorOne,
	BlendFactorDestinationAlpha: ebiten.BlendFactorOne,
	BlendOperationRGB:           ebiten.BlendOperationMax,
	BlendOperationAlpha:         ebiten.BlendOperationMax,
}

func colorToFloats(c color.Color) [4]float32 {
	r, g, b, a := c.RGBA()
	return [4]float32{float32(r) / 0xffff, float32(g) / 0xffff, float32(b) / 0xffff, float32(a) / 0xffff}
}

func colorToFloatsAlpha(c color.Color, alphaScale float64) [4]float32 {
	f := colorToFloats(c)
	f[3] *= float32(alphaScale)
	return f
}
