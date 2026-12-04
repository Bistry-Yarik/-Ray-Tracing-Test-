struct Object {
    float4 center;
    float4 extent;
    float4 color;
    float4 optics;
    float4 transfer;
    float4 rotation;
    float4 clip;
};
cbuffer Scene : register(b0) {
    uint4 frame; // width, height, object count, selected ID + 1
    float4 eye;
    float4 right; // w: panoramic projection
    float4 up;
    float4 forward; // w: maximum optical bounces
    uint4 counts; // light count, portal count
    uint4 lightIndices[16];
    uint4 portalIndices[16];
    Object objects[68];
};
RWBuffer<uint> pixels : register(u0);
static const float epsilon = 0.002;

struct Hit {
    float distance;
    int id;
    float3 normal;
};

bool visibleHit(Object object, float distance, float3 origin, float3 direction, float nearLimit) {
    return distance > nearLimit && dot(object.clip, float4(origin + direction * distance, 1)) >= -0.000001;
}

float3 rotateVector(float3 p, float4 q) {
    return p + 2 * cross(q.xyz, cross(q.xyz, p) + q.w * p);
}

Hit intersectScene(float3 origin, float3 direction, float limit, bool needNormal, float nearLimit) {
    Hit hit;
    hit.distance = limit;
    hit.id = -1;
    hit.normal = 0;
    [loop] for (uint i = 0; i < frame.z; ++i) {
        Object object = objects[i];
        if (object.optics.w != 0 && all(origin == eye.xyz)) continue;
        float3 q = origin - object.center.xyz;
        float3 e = object.extent.xyz;
        int shape = (int)object.center.w;
        float distance;
        float3 normal = 0;
        float3 localRay = direction;
        if (any(object.rotation.xyz != 0)) {
            q = rotateVector(q, object.rotation * float4(-1,-1,-1,1));
            localRay = rotateVector(direction, object.rotation * float4(-1,-1,-1,1));
        }
        if (shape >= 2) {
            if (abs(localRay.z) < 0.000001) continue;
            distance = -q.z / localRay.z;
            if (distance <= epsilon) continue;
            float2 uv = abs(q.xy + localRay.xy * distance);
            if (any(uv > e.xy) || (shape == 3 && dot(uv, uv) > e.x * e.x)) continue;
        } else if (shape == 1) {
            float3 inverse = lerp(-1.0, 1.0, step(0.0, localRay)) / max(abs(localRay), 0.0000001);
            float3 a = (-e - q) * inverse;
            float3 b = ( e - q) * inverse;
            float3 low = min(a, b), high = max(a, b);
            float near = max(low.x, max(low.y, low.z));
            float far = min(high.x, min(high.y, high.z));
            if (near > far) continue;
            distance = visibleHit(object, near, origin, direction, nearLimit) ? near : far;
            if (distance <= nearLimit || distance >= hit.distance) continue;
            if (needNormal) {
                float3 f = (q + localRay * distance) / e;
                float3 d = abs(f);
                if (d.x >= d.y && d.x >= d.z) normal.x = sign(f.x);
                else if (d.y >= d.z) normal.y = sign(f.y);
                else normal.z = sign(f.z);
            }
        } else {
            float3 d = localRay / e;
            q /= e;
            float a = dot(d, d), b = dot(q, d);
            float discriminant = b*b - a * (dot(q, q) - 1);
            if (discriminant < 0) continue;
            float root = sqrt(discriminant);
            distance = (-b - root) / a;
            if (!visibleHit(object, distance, origin, direction, nearLimit)) distance = (-b + root) / a;
            if (distance <= nearLimit || distance >= hit.distance) continue;
            if (needNormal) normal = normalize((q + d * distance) / e);
        }
        if (distance < hit.distance && visibleHit(object, distance, origin, direction, nearLimit)) {
            hit.distance = distance;
            hit.id = (int)i;
            if (needNormal) hit.normal = rotateVector(normal, object.rotation);
        }
    }
    return hit;
}

Hit intersectScene(float3 origin, float3 direction, float limit, bool needNormal) {
    return intersectScene(origin, direction, limit, needNormal, epsilon);
}

float3 portalDirection(float3 direction, Object entry, Object destination) {
    return rotateVector(rotateVector(direction, entry.rotation * float4(-1,-1,-1,1)), destination.rotation);
}
float3 portalPoint(float3 position, Object entry, Object destination) {
    return destination.center.xyz + portalDirection(position - entry.center.xyz, entry, destination)
        * (destination.extent.x / entry.extent.x);
}

int portalDestination(float3 position, Object entry) {
    int first = (int)entry.extent.w;
    int alternate = (int)entry.transfer.x - 1;
    Object exitGate = objects[first];
    if (alternate >= 0 && dot(exitGate.clip, float4(portalPoint(position, entry, exitGate), 1)) < -0.000001)
        return alternate;
    return first;
}

float3 lightAlong(float3 surfacePoint, float3 normal, Object source, int lightID, int gate) {
    float3 lightPosition = source.center.xyz;
    if (gate >= 0) {
        Object entry = objects[gate];
        lightPosition = portalPoint(lightPosition, objects[(int)entry.extent.w], entry);
    }
    float3 delta = lightPosition - surfacePoint;
    float distance2 = dot(delta, delta);
    if (distance2 < epsilon) return 0;
    float distance = sqrt(distance2);
    float3 direction = delta / distance;
    float cosine = dot(normal, direction);
    if (cosine <= 0) return 0;
    Hit hit = intersectScene(surfacePoint, direction, distance, false);
    if (gate >= 0) {
        if (hit.id != gate) return 0;
        Object entry = objects[gate];
        Object destination = objects[(int)entry.extent.w];
        float remaining = (distance - hit.distance) * destination.extent.x / entry.extent.x;
        float3 crossing = surfacePoint + direction * hit.distance;
        if (portalDestination(crossing, entry) != (int)entry.extent.w) return 0;
        float3 exitPosition = portalPoint(crossing, entry, destination);
        float3 outgoing = portalDirection(direction, entry, destination);
        hit = intersectScene(exitPosition + outgoing * (2 * epsilon), outgoing, remaining - 2 * epsilon, false);
    }
    float transmission = 1;
    if (hit.id >= 0 && hit.id != lightID) {
        Object obstacle = objects[hit.id];
        transmission = obstacle.optics.y * (1 - obstacle.optics.x);
    }
    float extent = max(source.extent.x, max(source.extent.y, source.extent.z));
    return source.color.rgb * (5 * cosine * source.color.w * extent * transmission / (2 + distance2));
}

float3 lighting(float3 surfacePoint, float3 normal, int surface) {
    float3 color = 0;
    [loop] for (uint n = 0; n < counts.x; ++n) {
        int i = (int)lightIndices[n / 4][n % 4];
        if (i == surface) continue;
        Object source = objects[i];
        color += lightAlong(surfacePoint, normal, source, i, -1);
        [loop] for (uint p = 0; p < counts.y; ++p) {
            int gate = (int)portalIndices[p / 4][p % 4];
            color += lightAlong(surfacePoint, normal, source, i, gate);
        }
    }
    return color;
}

struct Ray {
    float3 origin;
    float3 direction;
    float3 energy;
    int depth;
    bool crossedPortal;
};

// Each of the 32 threads owns a disjoint 16-slot stack. FXC can index
// group memory without unrolling the ray traversal loop.
groupshared float4 origins[512];
groupshared float4 directions[512];
groupshared float4 energies[512];

void pushRay(uint start, inout int count, Ray ray, int limit) {
    if (count < limit && max(ray.energy.x, max(ray.energy.y, ray.energy.z)) >= .005) {
        origins[start + count] = float4(ray.origin, ray.depth);
        directions[start + count] = float4(ray.direction, ray.crossedPortal ? 1 : 0);
        energies[start + count] = float4(ray.energy, 0);
        count++;
    }
}

uint rayHash(uint n) {
    n = (n ^ (n >> 16)) * 0x7feb352du;
    n = (n ^ (n >> 15)) * 0x846ca68bu;
    return (n ^ (n >> 16)) >> 8;
}

float3 scatterDirection(float3 outgoing, float3 normal, uint seed, float accuracy, int raySample) {
    if (accuracy >= 1) return outgoing;
    float u = (rayHash(seed) / 16777216.0 + raySample) * 0.25;
    float sine, cosine;
    sincos(6.28318530718 * (rayHash(seed ^ 0xa511e9b3u) / 16777216.0 + raySample * .618034), sine, cosine);
    float3 axis = abs(normal.y) < .99 ? float3(0, 1, 0) : float3(1, 0, 0);
    float3 tangent = normalize(cross(axis, normal));
    float3 sampleDirection = sqrt(u) * (cosine * tangent + sine * cross(normal, tangent)) + sqrt(1 - u) * normal;
    return normalize(lerp(sampleDirection, outgoing, accuracy));
}

float addTransmission(uint start, inout int count, Ray ray, float3 position,
                       float3 normal, bool front, float index, float3 mask,
                       float glass, float3 tint, float cosine, uint seed, float accuracy, int raySample) {
    float3 spectrum = ray.energy * mask;
    if (max(spectrum.x, max(spectrum.y, spectrum.z)) < .005) return 0;
    index = max(1, index);
    float3 direction = refract(ray.direction, normal, front ? 1.0 / index : index);
    float base = (index - 1) / (index + 1);
    float fresnel = dot(direction, direction) < .5 ? 1 : base * base + (1 - base * base) * pow(1 - cosine, 5);
    if (fresnel >= 1) return glass;
    Ray child;
    child.origin = position;
    child.direction = scatterDirection(direction, -normal, seed, accuracy, raySample);
    child.energy = spectrum * glass * (1 - fresnel) * tint;
    child.depth = ray.depth + 1;
    child.crossedPortal = ray.crossedPortal;
    pushRay(start, count, child, 15);
    return glass * fresnel;
}

float3 trace(float3 origin, float3 direction, Hit first, uint threadIndex, uint seed, int raySample, out int visibleID, out bool scattered) {
    scattered = false;
    visibleID = -1;
    uint stackStart = threadIndex * 16;
    origins[stackStart] = float4(origin, 0);
    directions[stackStart] = float4(direction, 0);
    energies[stackStart] = float4(1, 1, 1, 0);
    int count = 1;
    float3 result = 0;
    [loop] for (int steps = 0; steps < 128; ++steps) {
        if (count == 0) break;
        --count;
        bool primary = steps == 0;
        Ray ray;
        ray.origin = origins[stackStart + count].xyz;
        ray.direction = directions[stackStart + count].xyz;
        ray.energy = energies[stackStart + count].xyz;
        ray.depth = (int)origins[stackStart + count].w;
        ray.crossedPortal = directions[stackStart + count].w != 0;
        Hit hit = first;
        if (ray.depth != 0) hit = intersectScene(ray.origin, ray.direction, 100, true);
        [loop] for (int hop = 0; hop <= 128 && hit.id >= 0; ++hop) {
            Object gate = objects[hit.id];
            if (gate.center.w < 2) break;
            float3 position = ray.origin + ray.direction * hit.distance;
            float3 localPosition = rotateVector(position - gate.center.xyz, gate.rotation * float4(-1,-1,-1,1));
            float2 local = abs(localPosition.xy) / gate.extent.xy;
            float edge = gate.center.w == 3 ? length(local) : max(local.x, local.y);
            if (edge > .95) {
                float transmission = gate.optics.y;
                result += ray.energy * gate.color.rgb * (1 - transmission + 4 * gate.color.w);
                ray.energy *= transmission;
                if (transmission <= 0) {
                    hit.id = -1;
                    break;
                }
            }
            if (steps >= 128 || (ray.crossedPortal && ray.depth >= (int)forward.w)) {
                hit.id = -1;
                break;
            }
            ++steps;
            if (ray.crossedPortal) ++ray.depth;
            ray.crossedPortal = true;
            Object destination = objects[portalDestination(position, gate)];
            ray.direction = portalDirection(ray.direction, gate, destination);
            ray.origin = portalPoint(position, gate, destination) + ray.direction * 0.000002;
            hit = intersectScene(ray.origin, ray.direction, 100, true, 0.000001);
        }
        if (hit.id < 0) continue;
        Object object = objects[hit.id];
        if (object.center.w >= 2) continue;
        if (primary) visibleID = hit.id;
        float3 surfacePoint = ray.origin + ray.direction * hit.distance;
        bool front = dot(ray.direction, hit.normal) < 0;
        float3 normal = front ? hit.normal : -hit.normal;
        float3 bias = normal * (2 * epsilon);
        float glass = (1 - object.optics.x) * object.optics.y;
        float diffuse = 1 - object.optics.x - glass;
        result += ray.energy * object.color.rgb * (4 * object.color.w);
        if (diffuse > .001)
            result += ray.energy * object.color.rgb * diffuse * lighting(surfacePoint + bias, normal, hit.id);
        if (ray.depth >= (int)forward.w) continue;
        float cosine = saturate(-dot(ray.direction, normal));
        float3 reflection = object.optics.x;
        uint bounceSeed = seed + (uint)steps * 0x9e3779b9u;
        float accuracy = object.transfer.y;
        if (accuracy < 1 && (glass > .005 || object.optics.x > .005)) scattered = true;
        if (glass > 0) {
            float index = object.transfer.w;
            float3 tint = .6 + .4 * object.color.rgb;
            float3 position = surfacePoint - bias;
            if (object.optics.z > 0) {
                reflection.r += addTransmission(stackStart, count, ray, position, normal, front,
                    index - object.optics.z, float3(1, 0, 0), glass, tint, cosine, bounceSeed ^ 0x85ebca6bu, accuracy, raySample);
                reflection.g += addTransmission(stackStart, count, ray, position, normal, front,
                    index, float3(0, 1, 0), glass, tint, cosine, bounceSeed ^ 0x85ebca6bu, accuracy, raySample);
                reflection.b += addTransmission(stackStart, count, ray, position, normal, front,
                    index + object.optics.z, float3(0, 0, 1), glass, tint, cosine, bounceSeed ^ 0x85ebca6bu, accuracy, raySample);
            } else {
                reflection += addTransmission(stackStart, count, ray, position, normal, front,
                    index, float3(1, 1, 1), glass, tint, cosine, bounceSeed ^ 0x85ebca6bu, accuracy, raySample);
            }
        }
        Ray reflected;
        reflected.origin = surfacePoint + bias;
        reflected.direction = scatterDirection(reflect(ray.direction, normal), normal, bounceSeed, accuracy, raySample);
        reflected.energy = ray.energy * reflection;
        reflected.depth = ray.depth + 1;
        reflected.crossedPortal = ray.crossedPortal;
        pushRay(stackStart, count, reflected, 16);
    }
    return result;
}

[numthreads(8, 4, 1)]
void main(uint3 thread : SV_DispatchThreadID, uint threadIndex : SV_GroupIndex) {
    if (thread.x >= frame.x || thread.y >= frame.y) return;
    float2 uv = (float2(thread.xy) + .5) / float2(frame.xy) * 2 - 1;
    uv.y = -uv.y;
    float3 direction;
    if (right.w > .5) {
        float yaw = uv.x * 3.14159265, pitch = uv.y * 1.57079633;
        direction = forward.xyz * (cos(yaw)*cos(pitch)) + right.xyz * (sin(yaw)*cos(pitch)) + up.xyz * sin(pitch);
    } else {
        direction = normalize(forward.xyz + right.xyz * (.625 * uv.x * frame.x / frame.y) + up.xyz * (.625 * uv.y));
    }
    Hit hit = intersectScene(eye.xyz, direction, 100, true);
    int visibleID = -1;
    float3 color = 0;
    uint seed = thread.x + thread.y * 65537u;
    [loop] for (int raySample = 0; raySample < 4; ++raySample) {
        int pathID;
        bool scattered;
        color += trace(eye.xyz, direction, hit, threadIndex, seed, raySample, pathID, scattered);
        if (raySample == 0) {
            visibleID = pathID;
            if (!scattered) break;
        }
        if (raySample == 3) color *= 0.25;
    }
    uint id = hit.id < 0 ? 0 : (uint)objects[hit.id].transfer.z;
    if (id == 0 && hit.id >= 0 && objects[hit.id].optics.w == 0) id = (uint)(hit.id + 1);
    uint visiblePick = visibleID < 0 ? 0 : (uint)objects[visibleID].transfer.z;
    if (frame.w > 0 && (id == frame.w || visiblePick == frame.w)) color = .88 * color + .035;
    uint3 rgb = (uint3)(255 * sqrt(saturate(color / (1 + color))));
    pixels[thread.y * frame.x + thread.x] = rgb.r | (rgb.g << 8) | (rgb.b << 16) | (id << 24);
}
