#include <metal_stdlib>
using namespace metal;

// Each buffer is bound at the attribute's location. Fetch it in the shader
// so changing a VAO doesn't require a new pipeline. code packs ComponentType,
// component count, normalized and integer, in that order.
struct Attribute {
    uint offset, stride, divisor, code;
    uint4 value;
};
struct Draw {
    uint first, count, capture, stride;
    Attribute attr[16];
    uint width, height, complete;
};

inline uint4 attributeValue(const device uchar* bytes, uint offset, uint code) {
    const device uchar* p = bytes + offset;
    uint type = code & 255u, count = (code >> 8) & 255u;
    bool normalized = (code & 65536u) != 0, integer = (code & 131072u) != 0;
    uint4 result(0, 0, 0, integer ? 1u : as_type<uint>(1.0f));
    for (uint k = 0; k < 4; ++k) {
        if (k >= count) break;
        uint u;
        float scale;
        switch (type) {
        case 0: u = uint(int(reinterpret_cast<const device char*>(p)[k])); scale=127.0f; break;
        case 1: u = uint(p[k]); scale=255.0f; break;
        case 2: u = uint(int(reinterpret_cast<const device short*>(p)[k])); scale=32767.0f; break;
        case 3: u = uint(reinterpret_cast<const device ushort*>(p)[k]); scale=65535.0f; break;
        case 4: u = reinterpret_cast<const device uint*>(p)[k]; scale=2147483647.0f; break;
        case 5: u = reinterpret_cast<const device uint*>(p)[k]; scale=4294967295.0f; break;
        case 6: result[k] = reinterpret_cast<const device uint*>(p)[k]; continue;
        case 7: result[k] = as_type<uint>(float(reinterpret_cast<const device half*>(p)[k])); continue;
        default: {
            uint raw = *reinterpret_cast<const device uint*>(p) >> (10*k);
            uint n = k == 3 ? 2 : 10;
            if (type == 8) {
                u = uint(int(raw << (32-n)) >> (32-n));
                scale = float((1u << (n-1))-1u);
            } else {
                u = raw & ((1u << n)-1u);
                scale = float((1u << n)-1u);
            }
        }
        }
        if (integer) result[k] = u;
        else {
            float x = (type & 1u) ? float(u) : float(as_type<int>(u));
            result[k] = as_type<uint>(normalized ? max(x / scale, -1.0f) : x);
        }
    }
    return result;
}

inline uint4 attributeValue(const device uchar* bytes, constant Attribute& a,
                            uint vertexID, uint instanceID) {
    if (a.code == 0) return a.value;
    uint index = a.divisor ? instanceID / a.divisor : vertexID;
    return attributeValue(bytes, a.offset + a.stride * index, a.code);
}

template<typename T,typename U> inline T glMod(T a,U b) {
    return a - b * floor(a/b);
}
inline int glSign(int x) { return int(x > 0) - int(x < 0); }
template<typename T> inline T glSign(T x) { return select(select(T(0), T(-1), x < 0), T(1), x > 0); }
inline float glNormalize(float x) { return sign(x); }
inline float glRefract(float i, float n, float eta) {
    float d=n*i, k=1.0f-eta*eta*(1.0f-d*d);
    return k < 0.0f ? 0.0f : eta*i - (eta*d + sqrt(k))*n;
}


// GLSL ES coarse derivatives take the differences at the first lane of
// each 2x2 quad. Match the same choice on all lanes, including helpers.
template<typename T> inline T glDx(T x) { return quad_broadcast(dfdx(x), 0); }
template<typename T> inline T glDy(T x) { return quad_broadcast(dfdy(x), 0); }
template<typename T> inline T glWidth(T x) { return abs(glDx(x)) + abs(glDy(x)); }

// Clamp variable bit-field widths before shifting, including an empty
// field at the end of the word. U is the unsigned version of T.
template<typename T, typename U>
inline T wgslExtract(T word, uint offset, uint count) {
    offset = min(offset, 32u);
    count = min(count, 32u - offset);
    if (count == 0u) return T(0);
    U high = as_type<U>(word) << (32u - offset - count);
    return as_type<T>(high) >> (32u - count);
}

template<typename T, typename U>
inline T wgslInsert(T word, T bits, uint offset, uint count) {
    offset = min(offset, 32u);
    count = min(count, 32u - offset);
    if (count == 0u) return word;
    uint mask = (~0u >> (32u - count)) << offset;
    return as_type<T>((as_type<U>(word) & ~mask) | ((as_type<U>(bits) << offset) & mask));
}
