#include <metal_stdlib>
using namespace metal;

// One group per draw. Only the validated copy can reach Metal's command
// processor. Invalid arguments or a single bad vertex cancel the draw.
struct Limits {
    uint offset, length, vertices, instances, flags;
};
struct Indexed {
    uint count, instances, first;
    int base;
    uint instance;
};

kernel void validateIndexed(const device uint* args [[buffer(0)]],
                            const device uint* indices [[buffer(1)]],
                            device Indexed* output [[buffer(2)]],
                            constant Limits* limits [[buffer(3)]],
                            uint group [[threadgroup_position_in_grid]],
                            uint lane [[thread_index_in_threadgroup]],
                            uint lanes [[threads_per_threadgroup]]) {
    Limits l = limits[group];
    Indexed a = *reinterpret_cast<const device Indexed*>(args + l.offset);
    bool ok = a.instances && a.instances <= (1u << 24) &&
              a.count && a.count <= (1u << 24) / max(1u, a.instances) &&
              a.first <= l.length && a.count <= l.length - a.first &&
              (a.instance == 0 || (l.flags & 1u)) &&
              (l.instances == 0xffffffffu ||
               (a.instance <= l.instances && a.instances <= l.instances - a.instance));
    threadgroup atomic_uint bad;
    if (lane == 0) atomic_store_explicit(&bad, 0u, memory_order_relaxed);
    threadgroup_barrier(mem_flags::mem_threadgroup);
    if (ok) {
        for (uint i = lane; i < a.count; i += lanes) {
            uint pos = a.first + i;
            uint k = (l.flags & 2u) ? indices[pos] :
                reinterpret_cast<const device ushort*>(indices)[pos];
            uint v = k + uint(a.base);
            if (v >= l.vertices || (a.base < 0 ? v > k : v < k)) {
                atomic_store_explicit(&bad, 1u, memory_order_relaxed);
                break;
            }
        }
    }
    threadgroup_barrier(mem_flags::mem_threadgroup);
    if (lane == 0) {
        if (!ok || atomic_load_explicit(&bad, memory_order_relaxed)) a = Indexed{};
        output[group] = a;
    }
}
