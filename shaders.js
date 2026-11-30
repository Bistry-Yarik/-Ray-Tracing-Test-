const vertexSource = `#version 300 es
out vec2 uv;
void main() {
  vec2 vertex = vec2(float((gl_VertexID << 1) & 2), float(gl_VertexID & 2));
  uv = vertex;
  gl_Position = vec4(vertex * 2.0 - 1.0, 0.0, 1.0);
}`;

const pathSource = `#version 300 es
precision highp float;
precision highp int;

const int MAX_OBJECTS = 24;
const float PI = 3.14159265359;
const float EPSILON = 0.001;
const vec3 ROOM_MIN = vec3(-5.0, 0.0, -6.0);
const vec3 ROOM_MAX = vec3( 5.0, 5.0,  6.0);
const vec3 ROOM_CENTER = (ROOM_MIN + ROOM_MAX) * 0.5;
const vec3 ROOM_HALF = (ROOM_MAX - ROOM_MIN) * 0.5;

uniform vec3 uCamera;
uniform mat3 uCameraBasis;
uniform vec2 uResolution;
uniform int uPanorama;
uniform int uObjectCount;
uniform vec4 uGeometry[MAX_OBJECTS];
uniform vec4 uMaterial[MAX_OBJECTS];
uniform vec3 uOptics[MAX_OBJECTS]; // Shape (0 = sphere, 1 = box), emission, transmission.
uniform int uLightCount;
uniform int uLights[MAX_OBJECTS];
uniform int uFrame;
uniform int uBounceLimit;
uniform sampler2D uPrevious;
out vec4 pixel;

struct Hit {
  float distance;
  vec3 normal;
  int id; // -2 = miss, -1 = room, otherwise the index of an object.
};

struct Material {
  vec3 color;
  float reflection;
  float emission;
  float transparency;
};

struct LightSample {
  vec3 point;
  vec3 normal;
  float area;
};

uint rng;

float random() {
  rng = rng * 747796405u + 2891336453u;
  uint word = ((rng >> ((rng >> 28u) + 4u)) ^ rng) * 277803737u;
  return float(((word >> 22u) ^ word) >> 8u) * (1.0 / 16777216.0);
}

vec2 boxDistances(vec3 localOrigin, vec3 direction, vec3 halfExtent) {
  vec3 signDirection = mix(vec3(-1.0), vec3(1.0), greaterThanEqual(direction, vec3(0.0)));
  vec3 inverse = signDirection / max(abs(direction), vec3(1e-7));
  vec3 a = (-halfExtent - localOrigin) * inverse;
  vec3 b = (halfExtent - localOrigin) * inverse;
  vec3 near = min(a, b);
  vec3 far = max(a, b);
  return vec2(max(near.x, max(near.y, near.z)), min(far.x, min(far.y, far.z)));
}

vec3 boxNormal(vec3 localPoint, vec3 halfExtent) {
  vec3 p = localPoint / halfExtent;
  vec3 a = abs(p);
  if (a.x >= a.y && a.x >= a.z) return vec3(sign(p.x), 0.0, 0.0);
  if (a.y >= a.z) return vec3(0.0, sign(p.y), 0.0);
  return vec3(0.0, 0.0, sign(p.z));
}

Hit intersectScene(vec3 origin, vec3 direction, float limit) {
  Hit hit = Hit(limit, vec3(0.0), -2);
  vec2 room = boxDistances(origin - ROOM_CENTER, direction, ROOM_HALF);
  if (room.y > EPSILON && room.y < limit) {
    vec3 point = origin + direction * room.y;
    hit = Hit(room.y, -boxNormal(point - ROOM_CENTER, ROOM_HALF), -1);
  }

  for (int id = 0; id < MAX_OBJECTS; ++id) {
    if (id >= uObjectCount) break;
    vec4 geometry = uGeometry[id];
    vec3 localOrigin = origin - geometry.xyz;
    vec2 distances;
    bool box = uOptics[id].x > 0.5;
    if (box) {
      distances = boxDistances(localOrigin, direction, vec3(geometry.w));
      if (distances.x > distances.y) continue;
    } else {
      float projection = dot(localOrigin, direction);
      float discriminant = projection * projection - dot(localOrigin, localOrigin) + geometry.w * geometry.w;
      if (discriminant < 0.0) continue;
      float root = sqrt(discriminant);
      distances = vec2(-projection - root, -projection + root);
    }
    float distance = distances.x > EPSILON ? distances.x : distances.y;
    if (distance <= EPSILON || distance >= hit.distance) continue;
    vec3 localPoint = localOrigin + direction * distance;
    vec3 normal = box ? boxNormal(localPoint, vec3(geometry.w)) : normalize(localPoint);
    hit = Hit(distance, normal, id);
  }
  return hit;
}

Material surfaceMaterial(Hit hit, vec3 point) {
  if (hit.id >= 0) {
    vec4 material = uMaterial[hit.id];
    vec3 optics = uOptics[hit.id];
    return Material(material.rgb, material.a, optics.y, optics.z);
  }

  vec3 color = vec3(0.52, 0.54, 0.57);
  float reflection = 0.04;
  if (hit.normal.y > 0.5) {
    vec2 tile = abs(fract(point.xz * 0.5 + 0.5) - 0.5);
    float seam = smoothstep(0.485, 0.499, max(tile.x, tile.y));
    float checker = mod(floor(point.x * 0.5 + 0.5) + floor(point.z * 0.5 + 0.5), 2.0);
    color = vec3(0.34, 0.37, 0.42) * mix(mix(0.79, 1.0, checker), 0.51, seam);
    reflection = 0.22;
  } else if (hit.normal.x > 0.5) {
    color = vec3(0.53, 0.16, 0.075);
  } else if (hit.normal.x < -0.5) {
    color = vec3(0.055, 0.32, 0.39);
  } else if (abs(hit.normal.z) > 0.5) {
    float seam = smoothstep(0.485, 0.499, abs(fract(point.y * 1.1) - 0.5));
    color *= mix(1.0, 0.81, seam);
  }
  return Material(color, reflection, 0.0, 0.0);
}

vec3 cosineHemisphere(vec3 normal) {
  float radiusSquared = random();
  float angle = 2.0 * PI * random();
  vec3 tangent = normalize(cross(abs(normal.y) < 0.99 ? vec3(0, 1, 0) : vec3(1, 0, 0), normal));
  vec3 bitangent = cross(normal, tangent);
  return tangent * (cos(angle) * sqrt(radiusSquared)) + bitangent * (sin(angle) * sqrt(radiusSquared))
       + normal * sqrt(1.0 - radiusSquared);
}

LightSample sampleLight(int id) {
  vec4 geometry = uGeometry[id];
  float radius = geometry.w;
  if (uOptics[id].x < 0.5) {
    float z = 2.0 * random() - 1.0;
    float angle = 2.0 * PI * random();
    float xy = sqrt(1.0 - z * z);
    vec3 normal = vec3(xy * cos(angle), xy * sin(angle), z);
    return LightSample(geometry.xyz + radius * normal, normal, 4.0 * PI * radius * radius);
  }

  int face = int(random() * 6.0);
  float side = face % 2 == 0 ? 1.0 : -1.0;
  vec2 uv = vec2(random(), random()) * 2.0 - 1.0;
  vec3 offset;
  vec3 normal;
  if (face < 2) {
    offset = vec3(side, uv.x, uv.y);
    normal = vec3(side, 0, 0);
  } else if (face < 4) {
    offset = vec3(uv.x, side, uv.y);
    normal = vec3(0, side, 0);
  } else {
    offset = vec3(uv, side);
    normal = vec3(0, 0, side);
  }
  return LightSample(geometry.xyz + radius * offset, normal, 24.0 * radius * radius);
}

vec3 glassTint(vec3 color) {
  return sqrt(mix(vec3(1.0), color, 0.65));
}

// Direct-light visibility uses straight shadow rays with colored transmission.
vec3 lightVisibility(vec3 origin, vec3 direction, float remaining) {
  vec3 transmission = vec3(1.0);
  for (int layer = 0; layer < 6; ++layer) {
    if (remaining <= 3.0 * EPSILON) return transmission;
    Hit hit = intersectScene(origin, direction, remaining - 3.0 * EPSILON);
    if (hit.id == -2) return transmission;
    if (hit.id < 0) return vec3(0.0);
    float crossing = (1.0 - uMaterial[hit.id].a) * uOptics[hit.id].z;
    if (crossing < 0.005) return vec3(0.0);
    transmission *= crossing * glassTint(uMaterial[hit.id].rgb);
    float advance = hit.distance + 2.0 * EPSILON;
    remaining -= advance;
    origin += direction * advance;
  }
  return vec3(0.0);
}

vec3 directLight(vec3 point, vec3 normal) {
  if (uLightCount == 0) return vec3(0.0);
  int id = uLights[int(random() * float(uLightCount))];
  LightSample light = sampleLight(id);
  vec3 origin = point + normal * (2.0 * EPSILON);
  vec3 delta = light.point - origin;
  float distanceSquared = dot(delta, delta);
  if (distanceSquared < EPSILON) return vec3(0.0);
  vec3 direction = delta * inversesqrt(distanceSquared);
  float cosine = dot(normal, direction);
  float lightCosine = dot(light.normal, -direction);
  if (cosine <= 0.0 || lightCosine <= 0.0) return vec3(0.0);
  vec3 visible = lightVisibility(origin, direction, sqrt(distanceSquared));
  float factor = cosine * lightCosine * light.area * float(uLightCount) / (PI * distanceSquared);
  return visible * uMaterial[id].rgb * uOptics[id].y * factor;
}

vec3 trace(vec3 origin, vec3 direction) {
  vec3 radiance = vec3(0.0);
  vec3 throughput = vec3(1.0);
  bool specular = true;

  for (int bounce = 0; bounce < 7; ++bounce) {
    if (bounce >= uBounceLimit) break;
    Hit hit = intersectScene(origin, direction, 100.0);
    if (hit.id == -2) break;
    vec3 point = origin + direction * hit.distance;
    Material material = surfaceMaterial(hit, point);
    if (specular) radiance += throughput * material.color * material.emission;

    bool entering = dot(direction, hit.normal) < 0.0;
    vec3 normal = entering ? hit.normal : -hit.normal;
    float diffuse = (1.0 - material.reflection) * (1.0 - material.transparency);
    if (diffuse > 0.0) radiance += throughput * material.color * diffuse * directLight(point, normal);

    // Schlick Fresnel and Snell refraction for glass with IOR 1.5.
    float transmission = (1.0 - material.reflection) * material.transparency;
    float cosine = clamp(-dot(direction, normal), 0.0, 1.0);
    float fresnel = 0.04 + 0.96 * pow(1.0 - cosine, 5.0);
    vec3 refracted = refract(direction, normal, entering ? 1.0 / 1.5 : 1.5);
    if (dot(refracted, refracted) < 0.5) fresnel = 1.0;
    float reflection = material.reflection + transmission * fresnel;

    float choice = random();
    if (choice < reflection) {
      direction = reflect(direction, normal);
      throughput *= mix(vec3(1.0), sqrt(material.color), 0.45 * (1.0 - material.transparency));
      specular = true;
    } else if (choice < reflection + transmission * (1.0 - fresnel)) {
      direction = normalize(refracted);
      throughput *= glassTint(material.color);
      specular = true;
    } else {
      direction = cosineHemisphere(normal);
      throughput *= material.color;
      specular = false;
    }
    origin = point + normal * (dot(direction, normal) >= 0.0 ? 2.0 * EPSILON : -2.0 * EPSILON);
    if (max(throughput.r, max(throughput.g, throughput.b)) < 0.005) break;
  }
  return min(radiance, vec3(25.0));
}

vec3 cameraRay(vec2 uv) {
  if (uPanorama == 1) {
    float yaw = uv.x * PI;
    float pitch = uv.y * PI * 0.5;
    return uCameraBasis * vec3(sin(yaw) * cos(pitch), sin(pitch), cos(yaw) * cos(pitch));
  }
  vec2 fieldOfView = vec2(uResolution.x / uResolution.y, 1.0) * 0.625;
  return normalize(uCameraBasis * vec3(uv * fieldOfView, 1.0));
}

void main() {
  uvec2 p = uvec2(gl_FragCoord.xy);
  rng = (p.x * 1973u + p.y * 9277u + uint(uFrame) * 26699u) | 1u;
  vec2 jitter = vec2(random(), random()) - 0.5;
  vec2 uv = (gl_FragCoord.xy + jitter) * 2.0 / uResolution - 1.0;
  vec3 sampleColor = trace(uCamera, cameraRay(uv));
  if (uFrame > 0) {
    vec3 previous = texelFetch(uPrevious, ivec2(p), 0).rgb;
    sampleColor = mix(previous, sampleColor, 1.0 / (float(uFrame) + 1.0));
  }
  pixel = vec4(sampleColor, 1.0);
}`;

const displaySource = `#version 300 es
precision highp float;
uniform sampler2D uImage;
in vec2 uv;
out vec4 pixel;
void main() {
  vec3 color = texture(uImage, uv).rgb;
  color = (color * (2.51 * color + 0.03)) / (color * (2.43 * color + 0.59) + 0.14);
  pixel = vec4(pow(clamp(color, 0.0, 1.0), vec3(1.0 / 2.2)), 1.0);
}`;
