package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

type vector [3]float64

func (a vector) add(b vector, k float64) vector {
	return vector{a[0] + b[0]*k, a[1] + b[1]*k, a[2] + b[2]*k}
}

func (a vector) scale(k float64) vector {
	return vector{a[0] * k, a[1] * k, a[2] * k}
}

func (a vector) dot(b vector) float64 {
	return a[0]*b[0] + a[1]*b[1] + a[2]*b[2]
}

func (a vector) unit() vector {
	return a.scale(1 / math.Sqrt(a.dot(a)))
}

type renderObject struct {
	Position, Extent, Color  vector
	Shape                    int // 0: ellipsoid, 1: box, 2: square, 3: round
	Partner, Alternate, Pick int
	Clip                     [4]float64
	Reflection, Glass, Glow  float64
	IOR, Dispersion          float64
	Rotation                 [4]float64
	Player                   bool
	Accuracy                 *float64
}

func (o *renderObject) visibleHit(distance float64, origin, direction vector, nearLimit float64) bool {
	if distance <= nearLimit {
		return false
	}
	position := origin.add(direction, distance)
	return position.dot(vector{o.Clip[0], o.Clip[1], o.Clip[2]})+o.Clip[3] >= -.000001
}

func (o *renderObject) refractiveIndex() float64 {
	if o.IOR == 0 {
		return 1.5
	}
	return o.IOR
}

type renderScene struct {
	BounceLimit   *float64
	Width, Height int
	Position      vector
	Right, Up     vector
	Forward       vector
	Panorama      bool
	Selected      int
	Objects       []renderObject
	lights        []int
}

const rayBias = .002

type rayHit struct {
	t      float64
	index  int
	normal vector
}

func (v vector) rotate(q [4]float64, inverse bool) vector {
	x, y, z, w := q[0], q[1], q[2], q[3]
	if x == 0 && y == 0 && z == 0 {
		return v
	}
	if inverse {
		x, y, z = -x, -y, -z
	}
	a, b, c := 2*(y*v[2]-z*v[1]), 2*(z*v[0]-x*v[2]), 2*(x*v[1]-y*v[0])
	return vector{v[0] + w*a + y*c - z*b, v[1] + w*b + z*a - x*c, v[2] + w*c + x*b - y*a}
}

func (s *renderScene) intersect(origin, direction vector, limit float64) rayHit {
	return s.intersectNear(origin, direction, limit, rayBias)
}

func (s *renderScene) intersectNear(origin, direction vector, limit, nearLimit float64) rayHit {
	hit := rayHit{t: limit, index: -1}
	for i := range s.Objects {
		o := &s.Objects[i]
		if o.Player && origin == s.Position {
			continue
		}
		local := origin.add(o.Position, -1).rotate(o.Rotation, true)
		localRay := direction.rotate(o.Rotation, true)
		var t float64
		var normal vector
		switch o.Shape {
		case 2, 3:
			if math.Abs(localRay[2]) < 1e-8 {
				continue
			}
			t = -local[2] / localRay[2]
			if t <= rayBias || t >= hit.t {
				continue
			}
			x, y := local[0]+localRay[0]*t, local[1]+localRay[1]*t
			if math.Abs(x) > o.Extent[0] || math.Abs(y) > o.Extent[1] ||
				(o.Shape == 3 && x*x+y*y > o.Extent[0]*o.Extent[0]) {
				continue
			}
		case 1:
			near, far := -math.MaxFloat64, math.MaxFloat64
			nearAxis, farAxis := 0, 0
			for axis, d := range localRay {
				e, p := o.Extent[axis], local[axis]
				if math.Abs(d) < 1e-8 {
					if math.Abs(p) > e {
						near = math.MaxFloat64
						break
					}
					continue
				}
				lo, hi := (-e-p)/d, (e-p)/d
				if lo > hi {
					lo, hi = hi, lo
				}
				if lo > near {
					near, nearAxis = lo, axis
				}
				if hi < far {
					far, farAxis = hi, axis
				}
			}
			if near > far {
				continue
			}
			t, normal[nearAxis] = near, -math.Copysign(1, localRay[nearAxis])
			if !o.visibleHit(t, origin, direction, nearLimit) {
				normal = vector{}
				t, normal[farAxis] = far, math.Copysign(1, localRay[farAxis])
			}
		default:
			q, d := local, localRay
			for axis, e := range o.Extent {
				q[axis] /= e
				d[axis] /= e
			}
			a, b := d.dot(d), q.dot(d)
			disc := b*b - a*(q.dot(q)-1)
			if disc < 0 {
				continue
			}
			root := math.Sqrt(disc)
			t = (-b - root) / a
			if !o.visibleHit(t, origin, direction, nearLimit) {
				t = (-b + root) / a
			}
			if t <= nearLimit || t >= hit.t {
				continue
			}
			normal = q.add(d, t)
			for axis, e := range o.Extent {
				normal[axis] /= e
			}
			normal = normal.unit()
		}
		if t < hit.t && o.visibleHit(t, origin, direction, nearLimit) {
			hit = rayHit{t, i, normal.rotate(o.Rotation, false)}
		}
	}
	return hit
}

func portalPoint(point vector, entry, exit *renderObject) vector {
	return exit.Position.add(portalDirection(point.add(entry.Position, -1), entry, exit), exit.Extent[0]/entry.Extent[0])
}

func portalDirection(direction vector, entry, exit *renderObject) vector {
	return direction.rotate(entry.Rotation, true).rotate(exit.Rotation, false)
}

func (s *renderScene) portalDestination(point vector, entry *renderObject) *renderObject {
	exit := &s.Objects[entry.Partner]
	if entry.Alternate > 0 {
		position := portalPoint(point, entry, exit)
		if position.dot(vector{exit.Clip[0], exit.Clip[1], exit.Clip[2]})+exit.Clip[3] < -.000001 {
			return &s.Objects[entry.Alternate-1]
		}
	}
	return exit
}

func (s *renderScene) lighting(point, normal vector, current int) vector {
	var light vector
	for _, index := range s.lights {
		if index == current {
			continue
		}
		lamp := &s.Objects[index]
		for gate := -1; gate < len(s.Objects); gate++ {
			lampPoint := lamp.Position
			var entry, exit *renderObject
			if gate >= 0 {
				entry = &s.Objects[gate]
				if entry.Shape < 2 {
					continue
				}
				exit = &s.Objects[entry.Partner]
				lampPoint = portalPoint(lampPoint, exit, entry)
			}
			offset := lampPoint.add(point, -1)
			d2 := offset.dot(offset)
			if d2 < rayBias {
				continue
			}
			distance := math.Sqrt(d2)
			direction := offset.scale(1 / distance)
			cosine := normal.dot(direction)
			if cosine <= 0 {
				continue
			}
			hit := s.intersect(point, direction, distance)
			if gate >= 0 {
				if hit.index != gate {
					continue
				}
				crossing := point.add(direction, hit.t)
				if s.portalDestination(crossing, entry) != exit {
					continue
				}
				outgoing := portalDirection(direction, entry, exit)
				exitPoint := portalPoint(crossing, entry, exit).add(outgoing, 2*rayBias)
				remaining := (distance-hit.t)*exit.Extent[0]/entry.Extent[0] - 2*rayBias
				hit = s.intersect(exitPoint, outgoing, remaining)
			}
			attenuation := 1.0
			if hit.index >= 0 && hit.index != index {
				obstacle := &s.Objects[hit.index]
				if obstacle.Glass <= 0 {
					continue
				}
				attenuation = obstacle.Glass * (1 - obstacle.Reflection)
			}
			size := max(lamp.Extent[0], lamp.Extent[1], lamp.Extent[2])
			light = light.add(lamp.Color, 5*cosine*lamp.Glow*size*attenuation/(2+d2))
		}
	}
	return light
}

func (a vector) cross(b vector) vector {
	return vector{a[1]*b[2] - a[2]*b[1], a[2]*b[0] - a[0]*b[2], a[0]*b[1] - a[1]*b[0]}
}

func rayHash(n uint32) float64 {
	n = (n ^ (n >> 16)) * 0x7feb352d
	n = (n ^ (n >> 15)) * 0x846ca68b
	return float64((n^(n>>16))>>8) / 16777216
}

func scatterDirection(outgoing, normal vector, accuracy float64, seed uint32, raySample int, scattered *bool) vector {
	if accuracy >= 1 {
		return outgoing
	}
	*scattered = true
	u := (rayHash(seed) + float64(raySample)) / 4
	s, c := math.Sincos(2 * math.Pi * (rayHash(seed^0xa511e9b3) + float64(raySample)*.618034))
	axis := vector{0, 1, 0}
	if math.Abs(normal[1]) >= .99 {
		axis = vector{1, 0, 0}
	}
	tangent := axis.cross(normal).unit()
	radial := math.Sqrt(u)
	sample := normal.scale(math.Sqrt(1-u)).add(tangent, radial*c).add(normal.cross(tangent), radial*s)
	return sample.scale(1-accuracy).add(outgoing, accuracy).unit()
}

func (o renderObject) rayAccuracy() float64 {
	if o.Accuracy == nil {
		return 1
	}
	return *o.Accuracy
}

func (s *renderScene) trace(origin, direction vector, hit rayHit, depth float64, budget *int, spectrum int, crossedPortal bool, visiblePick *int, seed uint32, raySample int, scattered *bool) vector {
	if *budget <= 0 {
		return vector{}
	}
	*budget--
	var rimLight vector
	throughput := 1.0
	for hit.index >= 0 && s.Objects[hit.index].Shape >= 2 {
		portal := &s.Objects[hit.index]
		point := origin.add(direction, hit.t)
		local := point.add(portal.Position, -1).rotate(portal.Rotation, true)
		x, y := math.Abs(local[0]), math.Abs(local[1])
		edge := max(x, y)
		if portal.Shape == 3 {
			edge = math.Hypot(x, y)
		}
		if edge > portal.Extent[0]*.95 {
			rimLight = rimLight.add(portal.Color, throughput*(1-portal.Glass+4*portal.Glow))
			throughput *= portal.Glass
			if throughput == 0 {
				return rimLight
			}
		}
		if *budget <= 0 || (crossedPortal && depth == 0) {
			return rimLight
		}
		*budget--
		if crossedPortal {
			depth--
		}
		crossedPortal = true
		exit := s.portalDestination(point, portal)
		direction = portalDirection(direction, portal, exit)
		origin = portalPoint(point, portal, exit).add(direction, .000002)
		hit = s.intersectNear(origin, direction, 100, .000001)
	}
	if hit.index < 0 {
		return rimLight
	}
	o := &s.Objects[hit.index]
	if visiblePick != nil {
		*visiblePick = o.Pick
	}
	point := origin.add(direction, hit.t)
	normal := hit.normal
	entering := direction.dot(normal) <= 0
	if !entering {
		normal = normal.scale(-1)
	}
	front := point.add(normal, 2*rayBias)
	glass := (1 - o.Reflection) * o.Glass
	diffuse := 1 - o.Reflection - glass
	color := o.Color.scale(4 * o.Glow)
	if diffuse > .001 {
		light := s.lighting(front, normal, hit.index)
		for axis := range color {
			color[axis] += o.Color[axis] * diffuse * light[axis]
		}
	}
	if depth == 0 {
		return rimLight.add(color, throughput)
	}
	incidence := max(0, min(1, -direction.dot(normal)))
	reflection := vector{o.Reflection, o.Reflection, o.Reflection}
	channels := 1
	if o.Dispersion > 0 {
		channels = 3
	}
	for channel := 0; channel < channels && glass > 0; channel++ {
		mask := spectrum
		if channels == 3 {
			mask &= 1 << channel
		}
		if mask == 0 {
			continue
		}
		index := o.refractiveIndex()
		if channels == 3 {
			index = max(1, index+float64(channel-1)*o.Dispersion)
		}
		eta := 1 / index
		if !entering {
			eta = index
		}
		d := 1 - eta*eta*(1-incidence*incidence)
		fresnel := 1.0
		if d >= 0 {
			base := (index - 1) / (index + 1)
			fresnel = base*base + (1-base*base)*math.Pow(1-incidence, 5)
		}
		for axis := range reflection {
			if mask&(1<<axis) != 0 {
				reflection[axis] += glass * fresnel
			}
		}
		transmission := glass * (1 - fresnel)
		if transmission > .005 {
			back := point.add(normal, -2*rayBias)
			refracted := direction.scale(eta).add(normal, eta*incidence-math.Sqrt(d))
			out := scatterDirection(refracted, normal.scale(-1), o.rayAccuracy(), (seed+uint32(128-*budget)*0x9e3779b9)^0x85ebca6b, raySample, scattered)
			seen := s.trace(back, out, s.intersect(back, out, 100), depth-1, budget, mask, crossedPortal, nil, seed, raySample, scattered)
			for axis := range color {
				if mask&(1<<axis) != 0 {
					color[axis] += transmission * seen[axis] * (.6 + .4*o.Color[axis])
				}
			}
		}
	}
	if max(reflection[0], reflection[1], reflection[2]) > .005 {
		out := scatterDirection(direction.add(normal, 2*incidence), normal, o.rayAccuracy(), seed+uint32(128-*budget)*0x9e3779b9, raySample, scattered)
		seen := s.trace(front, out, s.intersect(front, out, 100), depth-1, budget, spectrum, crossedPortal, nil, seed, raySample, scattered)
		for axis := range color {
			color[axis] += reflection[axis] * seen[axis]
		}
	}
	return rimLight.add(color, throughput)
}

func (s *renderScene) bounceLimit() float64 {
	if s.BounceLimit == nil {
		return 3
	}
	return *s.BounceLimit
}

func renderFrame(s *renderScene) []byte {
	depth := s.bounceLimit()
	s.lights = s.lights[:0]
	for i, object := range s.Objects {
		if object.Shape < 2 && object.Glow > 0 {
			s.lights = append(s.lights, i)
		}
	}
	pixels := s.Width * s.Height
	frame := make([]byte, pixels*5)
	workers := min(runtime.GOMAXPROCS(0), s.Height, 8)
	var group sync.WaitGroup
	group.Add(workers)
	for worker := 0; worker < workers; worker++ {
		go func(y0, y1 int) {
			defer group.Done()
			for y := y0; y < y1; y++ {
				v := 1 - 2*(float64(y)+.5)/float64(s.Height)
				for x := 0; x < s.Width; x++ {
					u := 2*(float64(x)+.5)/float64(s.Width) - 1
					var direction vector
					if s.Panorama {
						sy, cy := math.Sincos(u * math.Pi)
						sp, cp := math.Sincos(v * math.Pi / 2)
						direction = s.Forward.scale(cy*cp).add(s.Right, sy*cp).add(s.Up, sp)
					} else {
						direction = s.Forward.add(s.Right, .625*u*float64(s.Width)/float64(s.Height)).add(s.Up, .625*v).unit()
					}
					hit := s.intersect(s.Position, direction, 100)
					budget := 128
					visiblePick := 0
					seed := uint32(x) + uint32(y)*65537
					scattered := false
					color := s.trace(s.Position, direction, hit, depth, &budget, 7, false, &visiblePick, seed, 0, &scattered)
					if scattered {
						for sample := 1; sample < 4; sample++ {
							budget = 128
							color = color.add(s.trace(s.Position, direction, hit, depth, &budget, 7, false, nil, seed, sample, &scattered), 1)
						}
						color = color.scale(.25)
					}
					pick := 0
					if hit.index >= 0 {
						pick = s.Objects[hit.index].Pick
						if pick == 0 && !s.Objects[hit.index].Player {
							pick = hit.index + 1
						}
					}
					pixel := y*s.Width + x
					for channel, value := range color {
						if s.Selected >= 0 && (pick == s.Selected+1 || visiblePick == s.Selected+1) {
							value = .88*value + .035
						}
						frame[pixel*4+channel] = uint8(255 * math.Sqrt(value/(1+value)))
					}
					frame[pixel*4+3] = 255
					frame[pixels*4+pixel] = uint8(pick)
				}
			}
		}(worker*s.Height/workers, (worker+1)*s.Height/workers)
	}
	group.Wait()
	return frame
}

func (s *renderScene) valid() bool {
	if depth := s.bounceLimit(); depth < 0 || depth != math.Trunc(depth) {
		return false
	}
	if s.Width < 1 || s.Width > 2560 || s.Height < 1 || s.Height > 1440 || len(s.Objects) > 68 {
		return false
	}
	for _, o := range s.Objects {
		if o.rayAccuracy() < 0 || o.rayAccuracy() > 1 {
			return false
		}
		if o.refractiveIndex() < 1 || o.refractiveIndex() > 3 || o.Dispersion < 0 || o.Dispersion > .3 || o.Pick < 0 || o.Pick > 68 || o.Shape < 0 || o.Shape > 3 || min(o.Extent[0], o.Extent[1], o.Extent[2]) <= 0 ||
			o.Reflection < 0 || o.Reflection > 1 || o.Glass < 0 || o.Glass > 1 || o.Glow < 0 || o.Glow > 1 ||
			min(o.Color[0], o.Color[1], o.Color[2]) < 0 || max(o.Color[0], o.Color[1], o.Color[2]) > 1 {
			return false
		}
		if o.Shape >= 2 && (o.Partner < 0 || o.Partner >= len(s.Objects) || s.Objects[o.Partner].Shape < 2 || o.Alternate < 0 || o.Alternate > len(s.Objects) || (o.Alternate > 0 && s.Objects[o.Alternate-1].Shape < 2)) {
			return false
		}
	}
	return true
}

var nativeFrameSlot = make(chan struct{}, 1)

func serveNativeFrame(w http.ResponseWriter, r *http.Request, render func(*renderScene) ([]byte, string, error)) {
	if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Origin") != "http://"+r.Host {
		http.Error(w, "Invalid frame request", http.StatusForbidden)
		return
	}
	var scene renderScene
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768)).Decode(&scene); err != nil || !scene.valid() {
		http.Error(w, "Invalid scene", http.StatusBadRequest)
		return
	}
	select {
	case nativeFrameSlot <- struct{}{}:
		defer func() { <-nativeFrameSlot }()
	default:
		http.Error(w, "Busy", http.StatusServiceUnavailable)
		return
	}
	started := time.Now()
	frame, backend, err := render(&scene)
	w.Header().Set("X-RayLab-Render-MS", strconv.FormatInt(time.Since(started).Milliseconds(), 10))
	w.Header().Set("X-RayLab-Backend", backend)
	if err != nil {
		detail := []rune(strings.ToValidUTF8(err.Error(), "?"))
		if len(detail) > 500 {
			detail = detail[:500]
		}
		w.Header().Set("X-RayLab-Detail", url.QueryEscape(string(detail)))
	}
	if frame == nil {
		http.Error(w, "Frame backend unavailable", http.StatusConflict)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(frame)
}
