// Package render holds Bloo's GPU-facing pieces: the glyph atlas, pane
// textures and the pane compositor.
package render

import (
	"image/color"
	"math"
	"slices"

	"github.com/hajimehoshi/ebiten/v2"
)

// Every pass draws a quad slightly larger than the shape it covers and
// passes positions through custom varyings, not dstPos: varyings are
// relative to the pane, so they are independent of where dst sits in its
// atlas and carry the pane's subpixel position exactly.
//
// Coverage is always clamp(0.5 - distance): a one pixel box filter that
// is subpixel-smooth in motion and perfectly hard on whole pixels.
const roundedBoxSrc = `
func roundedBox(p vec2, b vec2, r float) float {
	q := abs(p) - b + r
	return min(max(q.x, q.y), 0.0) + length(max(q, vec2(0))) - r
}
`

const paneShaderSrc = `
//kage:unit pixels
package main

var Half vec2 // half the pane's drawn size
var Radius float
var BorderWidth float
var Zoom float // destination pixels per texel
var Background vec4
var RingPlain vec4
var RingA vec4
var RingB vec4
var RingAxis vec2
var Focus float
var Glow float
var GlowSize float
var Brightness float
var Saturation float
` + roundedBoxSrc + `
// texel clamps i to the content, so neither the atlas nor transparent
// black can bleed into a filtered sample.
func texel(i vec2) vec4 {
	return imageSrc0At(imageSrc0Origin() + clamp(i, vec2(0), imageSrc0Size()-1) + 0.5)
}

// contentAt filters bilinearly. The fraction is quantized to 1/256
// texel, so content on whole pixels is an exact copy.
func contentAt(pos vec2) vec4 {
	u := floor((pos-0.5)*256+0.5) / 256
	i := floor(u)
	f := u - i
	top := mix(texel(i), texel(i+vec2(1, 0)), f.x)
	bottom := mix(texel(i+vec2(0, 1)), texel(i+vec2(1, 1)), f.x)
	edge := clamp(min(pos, imageSrc0Size()-pos)*Zoom+0.5, vec2(0), vec2(1))
	return mix(top, bottom, f.y) * edge.x * edge.y
}

// custom.xy: destination pixels from the pane's centre.
// custom.zw: texels from the content's top-left.
func Fragment(dstPos vec4, srcPos vec2, color vec4, custom vec4) vec4 {
	p := custom.xy
	d := roundedBox(p, Half, Radius)
	mask := clamp(0.5-d, 0, 1)
	if mask == 0 {
		return vec4(0)
	}

	content := contentAt(custom.zw)
	gray := dot(content.rgb, vec3(0.299, 0.587, 0.114))
	content.rgb = mix(vec3(gray), content.rgb, Saturation) * Brightness
	result := content + Background*(1-content.a)

	t := 0.5 + 0.5*dot(p/Half, RingAxis)/(abs(RingAxis.x)+abs(RingAxis.y))
	ringColor := mix(RingPlain, mix(RingA, RingB, clamp(t, 0, 1)), Focus)
	ring := clamp(d+BorderWidth+0.5, 0, 1) * min(BorderWidth, 1)
	result = ringColor*ring + result*(1-ringColor.a*ring)

	fall := clamp(1+(d+BorderWidth)/GlowSize, 0, 1)
	glow := Glow * fall * fall * fall * (1 - ring)
	result = ringColor*glow + result*(1-ringColor.a*glow)

	return result * mask * color.a
}
`

// shadowShaderSrc is a true gaussian blur of the rounded box: analytic
// along x, a short sum along y (after Evan Wallace). A pane's own shadow
// never shows inside it, however faded: that would darken the glass
// midway through every fade. DrawShadows' punch pass later multiplies the
// edge by 1-inside*alpha, hence the division.
const shadowShaderSrc = `
//kage:unit pixels
package main

var Half vec2
var Radius float
var Sigma float
var Offset float // how far the shadow sits below its pane
var Color vec4
` + roundedBoxSrc + `
func erf(x vec2) vec2 {
	s := sign(x)
	a := abs(x)
	v := 1 + (0.278393+(0.230389+0.078108*(a*a))*a)*a
	v *= v
	return s - s/(v*v)
}

func rowShadow(p vec2) float {
	delta := min(Half.y-Radius-abs(p.y), 0)
	curved := Half.x - Radius + sqrt(max(0, Radius*Radius-delta*delta))
	edges := 0.5 + 0.5*erf((p.x+vec2(-curved, curved))*(0.70710678/Sigma))
	return edges.y - edges.x
}

func Fragment(dstPos vec4, srcPos vec2, color vec4, custom vec4) vec4 {
	p := custom.xy
	from := clamp(-3*Sigma, p.y-Half.y, p.y+Half.y)
	to := clamp(3*Sigma, p.y-Half.y, p.y+Half.y)
	stride := (to - from) / 8
	y := from + stride*0.5
	sum := 0.0
	for i := 0; i < 8; i++ {
		sum += rowShadow(p-vec2(0, y)) * exp(-(y*y)/(2*Sigma*Sigma))
		y += stride
	}
	inside := clamp(0.5-roundedBox(p+vec2(0, Offset), Half, Radius), 0, 1)
	outside := (1 - inside) / max(1-inside*color.a, 0.0001)
	return Color * clamp(sum*stride*0.39894228/Sigma, 0, 1) * outside * color.a
}
`

// punchShaderSrc has exactly the pane shader's edge coverage, so the
// shadow resumes on the same subpixel where the pane stops.
const punchShaderSrc = `
//kage:unit pixels
package main

var Half vec2
var Radius float
` + roundedBoxSrc + `
func Fragment(dstPos vec4, srcPos vec2, color vec4, custom vec4) vec4 {
	return vec4(clamp(0.5-roundedBox(custom.xy, Half, Radius), 0, 1) * color.a)
}
`

// pass is one compiled shader plus uniform storage reused across draws
// (Ebitengine copies uniforms during the draw call).
type pass struct {
	shader *ebiten.Shader
	opts   ebiten.DrawTrianglesShaderOptions
}

func newPass(src string, blend ebiten.Blend, uniforms map[string]any) (*pass, error) {
	s, err := ebiten.NewShader([]byte(src))
	if err != nil {
		return nil, err
	}
	return &pass{shader: s, opts: ebiten.DrawTrianglesShaderOptions{Blend: blend, Uniforms: uniforms}}, nil
}

func (ps *pass) set(name string, v ...float32) {
	copy(ps.opts.Uniforms[name].([]float32), v)
}

// Shaders holds the compositor's passes, compiled once at startup.
type Shaders struct {
	pane, shadow, punch *pass

	vertices [4]ebiten.Vertex
}

var quadIndices = []uint16{0, 1, 2, 1, 3, 2}

func NewShaders() (*Shaders, error) {
	pane, err := newPass(paneShaderSrc, ebiten.BlendSourceOver, map[string]any{
		"Half": make([]float32, 2), "Radius": make([]float32, 1), "BorderWidth": make([]float32, 1),
		"Zoom": make([]float32, 1), "Background": make([]float32, 4),
		"RingPlain": make([]float32, 4), "RingA": make([]float32, 4), "RingB": make([]float32, 4),
		"RingAxis": make([]float32, 2), "Focus": make([]float32, 1),
		"Glow": make([]float32, 1), "GlowSize": make([]float32, 1),
		"Brightness": make([]float32, 1), "Saturation": make([]float32, 1),
	})
	if err != nil {
		return nil, err
	}
	shadow, err := newPass(shadowShaderSrc, blendMax, map[string]any{
		"Half": make([]float32, 2), "Radius": make([]float32, 1),
		"Sigma": make([]float32, 1), "Offset": make([]float32, 1), "Color": make([]float32, 4),
	})
	if err != nil {
		return nil, err
	}
	punch, err := newPass(punchShaderSrc, ebiten.BlendDestinationOut, map[string]any{
		"Half": make([]float32, 2), "Radius": make([]float32, 1),
	})
	if err != nil {
		return nil, err
	}
	return &Shaders{pane: pane, shadow: shadow, punch: punch}, nil
}

// PaneDraw is everything the compositor needs to draw one pane. Texture
// may be smaller or larger than W,H: it is anchored top-left and clipped,
// never stretched, and Background fills whatever it leaves uncovered.
type PaneDraw struct {
	Texture      *ebiten.Image
	X, Y, W, H   float64
	CornerRadius float64
	BorderWidth  float64

	BackgroundColor color.Color
	// BackgroundOpacity is the glass: it fades only the background, never
	// what the texture draws on it.
	BackgroundOpacity float64

	UnfocusedColor color.Color
	GradientColorA color.Color
	GradientColorB color.Color
	Angle          float64 // radians; the border gradient's current rotation
	FocusAmount    float64 // 0..1, crossfades plain border -> gradient
	GlowStrength   float64 // 0..1, peak coverage of the glow inside the border
	Brightness     float64 // applied to content, 1 = unchanged
	Saturation     float64 // applied to content, 1 = full color, 0 = grayscale

	// Opacity fades the pane and its shadow as one group.
	Opacity float64
	// Scale pops the whole pane around its centre. 0 means 1.
	Scale float64
	// DeviceScale is the Retina scale factor. 0 means 1.
	DeviceScale float64

	// ShadowRadius is a blur radius as in CSS: twice the gaussian's
	// standard deviation. 0 disables the shadow.
	ShadowColor   color.Color
	ShadowRadius  float64
	ShadowOpacity float64
	ShadowOffsetY float64
}

func (p *PaneDraw) scale() float64 {
	if p.Scale <= 0 {
		return 1
	}
	return p.Scale
}

func (p *PaneDraw) visible() bool {
	return p.Opacity > 0 && p.W > 0 && p.H > 0
}

// shape returns the pane's drawn centre, half size and corner radius.
func (p *PaneDraw) shape() (cx, cy, hw, hh, radius float64) {
	s := p.scale()
	hw, hh = p.W*s/2, p.H*s/2
	radius = max(min(p.CornerRadius*s, hw, hh), 0)
	return p.X + p.W/2, p.Y + p.H/2, hw, hh, radius
}

func (p *PaneDraw) overlaps(q PaneDraw) bool {
	px, py, phw, phh, _ := p.shape()
	qx, qy, qhw, qhh, _ := q.shape()
	return q.visible() && math.Abs(px-qx) < phw+qhw && math.Abs(py-qy) < phh+qhh
}

// CenterScalePoint scales the point (x,y) by factor around (cx,cy), so
// overlays like the cursor follow a pane's pop.
func CenterScalePoint(cx, cy, factor, x, y float64) (float64, float64) {
	return cx + (x-cx)*factor, cy + (y-cy)*factor
}

// quad fills s.vertices with a rect of half size hw,hh around cx,cy.
// Custom0/1 carry the offset from the centre, Custom2/3 the content
// position in texels.
func (s *Shaders) quad(cx, cy, hw, hh float64, p *PaneDraw) {
	zoom := p.scale()
	for i := range s.vertices {
		dx, dy := -hw, -hh
		if i&1 != 0 {
			dx = hw
		}
		if i&2 != 0 {
			dy = hh
		}
		s.vertices[i] = ebiten.Vertex{
			DstX: float32(cx + dx), DstY: float32(cy + dy),
			ColorR: 1, ColorG: 1, ColorB: 1, ColorA: float32(min(p.Opacity, 1)),
			Custom0: float32(dx), Custom1: float32(dy),
			Custom2: float32(p.W/2 + dx/zoom), Custom3: float32(p.H/2 + dy/zoom),
		}
	}
}

func (s *Shaders) draw(dst *ebiten.Image, ps *pass) {
	dst.DrawTrianglesShader(s.vertices[:], quadIndices, ps.shader, &ps.opts)
}

const glowSize = 14 // logical px the inner glow reaches

// DrawPane composites one pane in a single blend, so nothing inside it
// can show through anything else inside it while the group fades.
func (s *Shaders) DrawPane(dst *ebiten.Image, p *PaneDraw) {
	if !p.visible() {
		return
	}
	cx, cy, hw, hh, radius := p.shape()
	zoom := p.scale()
	device := p.DeviceScale
	if device <= 0 {
		device = 1
	}

	u := s.pane
	bg := premultiplied(p.BackgroundColor, p.BackgroundOpacity)
	plain, a, b := premultiplied(p.UnfocusedColor, 1), premultiplied(p.GradientColorA, 1), premultiplied(p.GradientColorB, 1)
	sin, cos := math.Sincos(p.Angle)
	u.set("Half", float32(hw), float32(hh))
	u.set("Radius", float32(radius))
	u.set("BorderWidth", float32(p.BorderWidth*zoom))
	u.set("Zoom", float32(zoom))
	u.set("Background", bg[:]...)
	u.set("RingPlain", plain[:]...)
	u.set("RingA", a[:]...)
	u.set("RingB", b[:]...)
	u.set("RingAxis", float32(cos), float32(sin))
	u.set("Focus", float32(p.FocusAmount))
	u.set("Glow", float32(min(p.GlowStrength, 1)))
	u.set("GlowSize", float32(glowSize*device*zoom))
	u.set("Brightness", float32(p.Brightness))
	u.set("Saturation", float32(p.Saturation))

	s.quad(cx, cy, hw+1, hh+1, p)
	u.opts.Images[0] = p.Texture
	s.draw(dst, u)
	u.opts.Images[0] = nil
}

// DrawPanes draws panes bottom to top. Where one overlaps those below, it
// replaces them in proportion to its opacity instead of blending over
// them: glass shows the desktop, never another pane's text.
func (s *Shaders) DrawPanes(dst *ebiten.Image, panes []PaneDraw) {
	for i := range panes {
		p := &panes[i]
		if p.visible() && slices.ContainsFunc(panes[:i], p.overlaps) {
			s.punchOut(dst, p)
			s.pane.opts.Blend = ebiten.BlendLighter // already made room for
		}
		s.DrawPane(dst, p)
		s.pane.opts.Blend = ebiten.BlendSourceOver
	}
}

func (s *Shaders) punchOut(dst *ebiten.Image, p *PaneDraw) {
	cx, cy, hw, hh, radius := p.shape()
	s.punch.set("Half", float32(hw), float32(hh))
	s.punch.set("Radius", float32(radius))
	s.quad(cx, cy, hw+1, hh+1, p)
	s.draw(dst, s.punch)
}

// DrawShadows draws every pane's shadow onto dst, before any pane body.
// They accumulate in scratch (same size as dst) with a max blend, so
// overlapping shadows don't compound; then each pane's interior is
// punched out in proportion to its opacity, because glass would otherwise
// show its neighbours' shadows.
func (s *Shaders) DrawShadows(dst, scratch *ebiten.Image, panes []PaneDraw) {
	scratch.Clear()
	drawn := false
	for i := range panes {
		p := &panes[i]
		if !p.visible() || p.ShadowRadius <= 0 || p.ShadowOpacity <= 0 {
			continue
		}
		cx, cy, hw, hh, radius := p.shape()
		sigma := p.ShadowRadius * p.scale() / 2
		offset := p.ShadowOffsetY * p.scale()
		clr := premultiplied(p.ShadowColor, p.ShadowOpacity)
		s.shadow.set("Half", float32(hw), float32(hh))
		s.shadow.set("Radius", float32(radius))
		s.shadow.set("Sigma", float32(sigma))
		s.shadow.set("Offset", float32(offset))
		s.shadow.set("Color", clr[:]...)
		s.quad(cx, cy+offset, hw+3*sigma, hh+3*sigma, p)
		s.draw(scratch, s.shadow)
		drawn = true
	}
	if !drawn {
		return
	}
	for i := range panes {
		if p := &panes[i]; p.visible() {
			s.punchOut(scratch, p)
		}
	}
	dst.DrawImage(scratch, nil)
}

// Both factors must be One: the zero value scales dst by 1-srcAlpha
// before taking the max.
var blendMax = ebiten.Blend{
	BlendFactorSourceRGB:        ebiten.BlendFactorOne,
	BlendFactorSourceAlpha:      ebiten.BlendFactorOne,
	BlendFactorDestinationRGB:   ebiten.BlendFactorOne,
	BlendFactorDestinationAlpha: ebiten.BlendFactorOne,
	BlendOperationRGB:           ebiten.BlendOperationMax,
	BlendOperationAlpha:         ebiten.BlendOperationMax,
}

// premultiplied returns c with its alpha scaled by opacity.
func premultiplied(c color.Color, opacity float64) [4]float32 {
	if c == nil {
		return [4]float32{}
	}
	r, g, b, a := c.RGBA()
	k := float32(max(min(opacity, 1), 0) / 0xffff)
	return [4]float32{float32(r) * k, float32(g) * k, float32(b) * k, float32(a) * k}
}
