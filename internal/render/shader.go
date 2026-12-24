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
// Filtering selects manual bilinear sampling (see bilinearAt) over the
// default exact nearest-texel fetch. Ebitengine's Kage shaders have no
// built-in linear sampler (imageSrc0At always rounds to the nearest
// texel) — fine, and exactly what keeps glyphs crisp, when the content
// is drawn 1:1, but Pane.Scale's open/close pop briefly draws this
// texture onto a differently-sized quad, where nearest sampling would
// look blocky. Nonzero while that animation is in flight; 0 at rest.
var Filtering float

func roundedBoxSDF(p vec2, b vec2, r float) float {
	q := abs(p) - b + vec2(r, r)
	return min(max(q.x, q.y), 0.0) + length(max(q, vec2(0, 0))) - r
}

func bilinearAt(pos vec2) vec4 {
	base := floor(pos)
	f := fract(pos)
	c00 := imageSrc0At(base)
	c10 := imageSrc0At(base + vec2(1, 0))
	c01 := imageSrc0At(base + vec2(0, 1))
	c11 := imageSrc0At(base + vec2(1, 1))
	top := mix(c00, c10, f.x)
	bottom := mix(c01, c11, f.x)
	return mix(top, bottom, f.y)
}

func Fragment(dstPos vec4, srcPos vec2, color vec4) vec4 {
	local := dstPos.xy - Origin
	d := roundedBoxSDF(local-ClipSize*0.5, ClipSize*0.5, Radius)
	edgeAlpha := 1.0 - smoothstep(-DeviceScale, 0.0, d)

	var base vec4
	if Filtering != 0 {
		base = bilinearAt(srcPos) * color
	} else {
		base = imageSrc0At(srcPos) * color
	}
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

	// Scale is Pane.Scale's current value: a pop-in/pop-out multiplier
	// (around the pane's own center) layered on top of X/Y/W/H, which
	// stay the pane's real, settled layout rect. DrawPane scales the
	// shadow, frame and content passes around that same center so all
	// three move in lockstep. Defaults to 1 (no-op) if left zero.
	Scale float64
	// Filtering requests manual bilinear sampling for the content pass
	// instead of the default exact nearest-texel fetch — set this while
	// Scale is actively animating (see contentShaderSrc's Filtering
	// uniform), not when it's at rest.
	Filtering bool

	// Shadow: a soft drop shadow drawn under the pane so it looks like
	// it's floating. Radius 0 disables it.
	ShadowColor   color.Color
	ShadowRadius  float64
	ShadowOffsetY float64
}

// CenterScalePoint scales the point (x,y) by factor around the center
// (cx,cy). Used to keep a pane's body (DrawPane), shadow, cursor and
// cursor trail all scaling in lockstep around the same point during an
// open/close pop animation (Pane.Scale), even though they're drawn
// through different paths (shaders here, plain vector draws in
// client/draw.go).
func CenterScalePoint(cx, cy, factor, x, y float64) (float64, float64) {
	return cx + (x-cx)*factor, cy + (y-cy)*factor
}

// CenterScaleRect scales a rect by factor around its own center.
func CenterScaleRect(x, y, w, h, factor float64) (sx, sy, sw, sh float64) {
	cx, cy := x+w/2, y+h/2
	sw, sh = w*factor, h*factor
	sx, sy = cx-sw/2, cy-sh/2
	return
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
	scale := p.Scale
	if scale <= 0 {
		scale = 1
	}
	centerX, centerY := p.X+p.W/2, p.Y+p.H/2

	// Shadow and frame are texture-independent rects, so scaling them
	// around the pane's center is just scaling X/Y/W/H — reuse the same
	// draw functions unchanged by handing them a pre-scaled copy. Border
	// width and corner radius scale too, so the border ring stays
	// proportionally sized against the shrinking/growing box instead of
	// holding constant pixel thickness while everything around it pops.
	scaled := p
	scaled.X, scaled.Y, scaled.W, scaled.H = CenterScaleRect(p.X, p.Y, p.W, p.H, scale)
	scaled.BorderWidth *= scale
	scaled.CornerRadius *= scale

	drawFramePass(dst, shaders.Frame, scaled, alpha)

	bounds := p.Texture.Bounds()
	tw, th := float64(bounds.Dx()), float64(bounds.Dy())
	clipW, clipH := min(tw, p.W), min(th, p.H)
	// Inset the content's clip by the border width so it never draws
	// over the border ring painted in the frame pass. Computed from the
	// *real*, unscaled rect: how much of the texture to reveal is a
	// function of actual layout geometry vs. the texture's stale
	// cols/rows, not of the cosmetic open/close pop.
	inset := p.BorderWidth
	if inset*2 >= clipW || inset*2 >= clipH {
		inset = 0
	}
	clipW -= 2 * inset
	clipH -= 2 * inset

	if DebugSkipShader {
		opts := &ebiten.DrawImageOptions{}
		opts.GeoM.Translate(p.X-centerX, p.Y-centerY)
		opts.GeoM.Scale(scale, scale)
		opts.GeoM.Translate(centerX, centerY)
		opts.ColorScale.ScaleAlpha(alpha)
		dst.DrawImage(p.Texture, opts)
		return
	}

	drawContentPass(dst, shaders.Content, p, centerX, centerY, scale, inset, clipW, clipH, alpha)
}

// drawContentPass draws the pane's content texture, anchored top-left
// and clipped exactly like before (never stretched by real geometry
// changes), then scales that already-clipped quad around the pane's
// center by factor — the same transform drawFramePass/DrawPaneShadow
// apply to their own rects, so the content visually pops in lockstep
// with the border/shadow instead of just being cropped by a shrinking
// clip window.
//
// DrawRectShader (used everywhere else in this file) requires its
// destination rect to exactly match its source image's size, which
// can't express "draw this texture onto a smaller-than-itself quad" —
// so this is the one pass that needs DrawTrianglesShader, whose
// (pixel-mode) Kage shaders drop that constraint.
func drawContentPass(dst *ebiten.Image, shader *ebiten.Shader, p PaneDraw, centerX, centerY, scale, inset, clipW, clipH float64, alpha float32) {
	if clipW <= 0 || clipH <= 0 {
		return
	}
	baseX, baseY := p.X+inset, p.Y+inset
	dx, dy := CenterScalePoint(centerX, centerY, scale, baseX, baseY)
	dw, dh := clipW*scale, clipH*scale

	var filtering float32
	if p.Filtering {
		filtering = 1
	}

	vertices := [4]ebiten.Vertex{
		{DstX: float32(dx), DstY: float32(dy), SrcX: 0, SrcY: 0, ColorR: 1, ColorG: 1, ColorB: 1, ColorA: alpha},
		{DstX: float32(dx + dw), DstY: float32(dy), SrcX: float32(clipW), SrcY: 0, ColorR: 1, ColorG: 1, ColorB: 1, ColorA: alpha},
		{DstX: float32(dx), DstY: float32(dy + dh), SrcX: 0, SrcY: float32(clipH), ColorR: 1, ColorG: 1, ColorB: 1, ColorA: alpha},
		{DstX: float32(dx + dw), DstY: float32(dy + dh), SrcX: float32(clipW), SrcY: float32(clipH), ColorR: 1, ColorG: 1, ColorB: 1, ColorA: alpha},
	}
	indices := []uint16{0, 1, 2, 1, 3, 2}

	opts := &ebiten.DrawTrianglesShaderOptions{}
	opts.Images[0] = p.Texture
	opts.Uniforms = map[string]any{
		"Origin":      [2]float32{float32(dx), float32(dy)},
		"ClipSize":    [2]float32{float32(dw), float32(dh)},
		"Radius":      float32(max(p.CornerRadius*scale-inset, 0)),
		"Brightness":  float32(p.Brightness),
		"Saturation":  float32(p.Saturation),
		"DeviceScale": float32(p.DeviceScale),
		"Filtering":   filtering,
	}
	dst.DrawTrianglesShader(vertices[:], indices, shader, opts)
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
	// Scale the shadow's rect around the pane's own center, exactly like
	// DrawPane does for the frame/content passes, so the shadow pops in
	// lockstep with the pane's body during an open/close animation
	// instead of staying full-size while the body shrinks under it.
	scale := p.Scale
	if scale <= 0 {
		scale = 1
	}
	p.X, p.Y, p.W, p.H = CenterScaleRect(p.X, p.Y, p.W, p.H, scale)
	p.CornerRadius *= scale
	p.ShadowRadius *= scale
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
