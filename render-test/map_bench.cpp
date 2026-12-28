// SPDX-License-Identifier: GPL-3.0-or-later
// Drawing speed test for vector maps on small Linux devices.
// Reads one local PMTiles file, draws fixed views in memory, prints times and memory. Writes nothing
// unless --out DIR is given. No screen, network, serial port or settings are touched.
#include <algorithm>
#include <array>
#include <chrono>
#include <cmath>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <ctime>
#include <list>
#include <map>
#include <memory>
#include <stdexcept>
#include <string>
#include <string_view>
#include <vector>
#include <fcntl.h>
#include <unistd.h>
#include <zlib.h>

using Bytes = std::vector<uint8_t>;
static double now_ms() {
    return std::chrono::duration<double, std::milli>(std::chrono::steady_clock::now().time_since_epoch()).count();
}

// ---------------------------------------------------------------- PMTiles
struct Reader {  // protobuf / varint reader with bounds checks
    const uint8_t *p, *e;
    bool more() const { return p < e; }
    uint64_t varint() {
        uint64_t r = 0;
        for (int s = 0; s < 64; s += 7) {
            if (p >= e) throw std::runtime_error("truncated varint");
            uint8_t c = *p++;
            r |= uint64_t(c & 127) << s;
            if (c < 128) return r;
        }
        throw std::runtime_error("bad varint");
    }
    Reader sub() {
        uint64_t n = varint();
        if (n > uint64_t(e - p)) throw std::runtime_error("truncated field");
        Reader r{p, p + n};
        p += n;
        return r;
    }
    void skip(int wire) {
        if (wire == 0) varint();
        else if (wire == 2) sub();
        else {
            int n = wire == 1 ? 8 : wire == 5 ? 4 : -1;
            if (n < 0 || e - p < n) throw std::runtime_error("bad field");
            p += n;
        }
    }
};

static Bytes gunzip(const Bytes& in) {
    z_stream z{};
    if (inflateInit2(&z, 15 + 32) != Z_OK) throw std::runtime_error("inflateInit");
    Bytes out(std::max<size_t>(in.size() * 3, 4096));
    z.next_in = const_cast<Bytef*>(in.data());
    z.avail_in = in.size();
    int rc;
    do {
        if (z.total_out == out.size()) {
            if (out.size() > (16u << 20)) { inflateEnd(&z); throw std::runtime_error("tile too large"); }
            out.resize(out.size() * 2);
        }
        z.next_out = out.data() + z.total_out;
        z.avail_out = out.size() - z.total_out;
        rc = inflate(&z, Z_NO_FLUSH);
    } while (rc == Z_OK);
    out.resize(z.total_out);
    inflateEnd(&z);
    if (rc != Z_STREAM_END) throw std::runtime_error("bad gzip data");
    return out;
}

class PMTiles {
    struct Entry { uint64_t id, run, len, off; };
    int fd;
    uint64_t u64(const Bytes& h, int o) { uint64_t v; memcpy(&v, &h[o], 8); return v; }
    uint64_t leaf_off, data_off;
    bool dir_gz, tile_gz;
    std::vector<Entry> root, leaf;
    uint64_t leaf_at = ~0ull;
    Bytes read(uint64_t off, uint64_t len) {
        if (len > (16u << 20)) throw std::runtime_error("block too large");
        Bytes b(len);
        if (pread(fd, b.data(), len, off) != ssize_t(len)) throw std::runtime_error("short read");
        return b;
    }
    std::vector<Entry> dir(uint64_t off, uint64_t len) {
        Bytes b = read(off, len);
        if (dir_gz) b = gunzip(b);
        Reader r{b.data(), b.data() + b.size()};
        uint64_t n = r.varint();
        if (n > b.size()) throw std::runtime_error("bad directory");
        std::vector<Entry> d(n);
        uint64_t id = 0;
        for (auto& x : d) x.id = id += r.varint();
        for (auto& x : d) x.run = r.varint();
        for (auto& x : d) x.len = r.varint();
        for (size_t i = 0; i < n; i++) {
            uint64_t v = r.varint();
            d[i].off = v == 0 && i ? d[i - 1].off + d[i - 1].len : v - 1;
        }
        return d;
    }
    static const Entry* find(const std::vector<Entry>& d, uint64_t id) {
        auto it = std::upper_bound(d.begin(), d.end(), id, [](uint64_t v, const Entry& x) { return v < x.id; });
        return it == d.begin() ? nullptr : &*--it;
    }
public:
    uint64_t bytes_read = 0;
    explicit PMTiles(const char* path) : fd(open(path, O_RDONLY | O_CLOEXEC)) {
        if (fd < 0) throw std::runtime_error("cannot open the map");
        Bytes h = read(0, 127);
        if (memcmp(h.data(), "PMTiles\3", 8)) throw std::runtime_error("not PMTiles v3");
        leaf_off = u64(h, 40);
        data_off = u64(h, 56);
        dir_gz = h[97] == 2;
        tile_gz = h[98] == 2;
        root = dir(u64(h, 8), u64(h, 16));
    }
    ~PMTiles() { close(fd); }
    static uint64_t tile_id(int z, uint32_t x, uint32_t y) {
        uint64_t id = ((1ull << (2 * z)) - 1) / 3;
        for (int64_t s = (1ll << z) / 2; s > 0; s /= 2) {
            uint32_t rx = (x & s) > 0, ry = (y & s) > 0;
            id += uint64_t(s) * s * ((3 * rx) ^ ry);
            if (!ry) {
                if (rx) { x = s - 1 - (x & (s - 1)); y = s - 1 - (y & (s - 1)); }
                else { x &= s - 1; y &= s - 1; }
                std::swap(x, y);
            } else { x &= s - 1; y &= s - 1; }
        }
        return id;
    }
    Bytes tile(int z, uint32_t x, uint32_t y) {
        uint64_t id = tile_id(z, x, y);
        const Entry* en = find(root, id);
        if (en && en->run == 0) {
            if (leaf_at != en->off) { leaf = dir(leaf_off + en->off, en->len); leaf_at = en->off; }
            en = find(leaf, id);
        }
        if (!en || en->run == 0 || id >= en->id + en->run) return {};
        bytes_read += en->len;
        Bytes b = read(data_off + en->off, en->len);
        return tile_gz ? gunzip(b) : b;
    }
};

// ---------------------------------------------------------------- style
enum Cls : uint8_t { NONE, FOREST, GRASS, BARREN, URBAN, WATER, STREAM, CONTOUR, CONTOUR5, BUILDING,
                     HIGHWAY, MAJOR, MINOR, PATH, RAIL, HIKE };
struct Tags { std::string_view kind, color; int64_t idx = 0, i = 0, n = 1; };
static Cls classify(std::string_view layer, const Tags& t, int geom) {
    auto k = t.kind;
    if (layer == "landcover" || layer == "landuse") {
        if (geom != 3) return NONE;
        if (k == "forest" || k == "wood") return FOREST;
        if (k == "grassland" || k == "park" || k == "meadow") return GRASS;
        if (k == "barren") return BARREN;
        if (k == "residential" || k == "urban_area") return URBAN;
        return NONE;
    }
    if (layer == "water") return geom == 3 ? WATER : geom == 2 ? STREAM : NONE;
    if (layer == "contours") return t.idx ? CONTOUR5 : CONTOUR;
    if (layer == "buildings") return geom == 3 ? BUILDING : NONE;
    if (layer == "hiking") return HIKE;
    if (layer == "roads" && geom == 2)
        return k == "highway" ? HIGHWAY : k == "major_road" ? MAJOR : k == "minor_road" ? MINOR : k == "path" ? PATH : k == "rail" ? RAIL : NONE;
    return NONE;
}
static uint8_t mark(std::string_view c) {
    return c == "red" ? 0 : c == "blue" ? 1 : c == "green" ? 2 : c == "yellow" ? 3 : 4;
}
static const uint32_t MARKS[5] = {0xd91a1a, 0x1a4dd9, 0x008c33, 0xf2cc00, 0xbf1a99};

// ---------------------------------------------------------------- vector tile
struct Part { uint32_t start, count; Cls cls; uint8_t color, i, n; int16_t x0, y0, x1, y1; };
struct Tile {
    std::vector<int16_t> pts;  // x, y; coordinates scaled to 4096
    std::vector<Part> parts;
    size_t bytes() const { return pts.capacity() * 2 + parts.capacity() * sizeof(Part) + sizeof(*this); }
};
static int16_t s16(int64_t v) { return int16_t(std::clamp<int64_t>(v, -32768, 32767)); }

static void decode_layer(Reader L, Tile& out) {
    std::string_view name;
    std::vector<std::string_view> keys;
    struct Val { std::string_view s; int64_t i = 0; };
    std::vector<Val> vals;
    std::vector<Reader> feats;
    uint64_t extent = 4096;
    while (L.more()) {
        uint64_t t = L.varint();
        int f = t >> 3, w = t & 7;
        if (f == 1 && w == 2) { Reader r = L.sub(); name = {(const char*)r.p, size_t(r.e - r.p)}; }
        else if (f == 2 && w == 2) feats.push_back(L.sub());
        else if (f == 3 && w == 2) { Reader r = L.sub(); keys.push_back({(const char*)r.p, size_t(r.e - r.p)}); }
        else if (f == 4 && w == 2) {
            Reader r = L.sub();
            Val v;
            while (r.more()) {
                uint64_t q = r.varint();
                int vf = q >> 3, vw = q & 7;
                if (vf == 1 && vw == 2) { Reader s = r.sub(); v.s = {(const char*)s.p, size_t(s.e - s.p)}; }
                else if (vw == 0) { uint64_t n = r.varint(); v.i = vf == 6 ? int64_t(n >> 1) ^ -int64_t(n & 1) : int64_t(n); }
                else r.skip(vw);
            }
            vals.push_back(v);
        } else if (f == 5 && w == 0) extent = std::max<uint64_t>(1, L.varint());
        else L.skip(w);
    }
    if (name == "places" || name == "pois" || name == "boundaries" || name == "earth") return;
    for (Reader F : feats) {
        Reader tags{nullptr, nullptr}, geo{nullptr, nullptr};
        int type = 0;
        while (F.more()) {
            uint64_t t = F.varint();
            int f = t >> 3, w = t & 7;
            if (f == 2 && w == 2) tags = F.sub();
            else if (f == 3 && w == 0) type = F.varint();
            else if (f == 4 && w == 2) geo = F.sub();
            else F.skip(w);
        }
        Tags T;
        while (tags.more()) {
            uint64_t k = tags.varint(), v = tags.varint();
            if (k >= keys.size() || v >= vals.size()) throw std::runtime_error("bad tag");
            auto K = keys[k];
            if (K == "kind") T.kind = vals[v].s;
            else if (K == "color") T.color = vals[v].s;
            else if (K == "idx") T.idx = vals[v].i;
            else if (K == "i") T.i = vals[v].i;
            else if (K == "n") T.n = vals[v].i;
        }
        Cls c = type == 1 ? NONE : classify(name, T, type);
        if (c == NONE) continue;
        int64_t x = 0, y = 0;
        Part P{};
        auto begin = [&] {
            P = Part{uint32_t(out.pts.size() / 2), 0, c, mark(T.color), uint8_t(T.i), uint8_t(std::clamp<int64_t>(T.n, 1, 8)),
                     32767, 32767, -32768, -32768};
        };
        auto end = [&] { if (P.count >= 2) out.parts.push_back(P); P.count = 0; };
        begin();
        while (geo.more()) {
            uint32_t cmd = geo.varint();
            uint32_t op = cmd & 7, n = cmd >> 3;
            if (op == 7) continue;
            if (op != 1 && op != 2) throw std::runtime_error("bad geometry");
            for (; n; n--) {
                uint64_t a = geo.varint(), b = geo.varint();
                x += int64_t(a >> 1) ^ -int64_t(a & 1);
                y += int64_t(b >> 1) ^ -int64_t(b & 1);
                if (op == 1) { end(); begin(); }
                int16_t X = s16(x * 4096 / int64_t(extent)), Y = s16(y * 4096 / int64_t(extent));
                out.pts.push_back(X);
                out.pts.push_back(Y);
                P.count++;
                P.x0 = std::min(P.x0, X); P.x1 = std::max(P.x1, X);
                P.y0 = std::min(P.y0, Y); P.y1 = std::max(P.y1, Y);
            }
        }
        end();
    }
}
static std::shared_ptr<Tile> decode(const Bytes& b) {
    auto t = std::make_shared<Tile>();
    Reader r{b.data(), b.data() + b.size()};
    while (r.more()) {
        uint64_t k = r.varint();
        if ((k >> 3) == 3 && (k & 7) == 2) decode_layer(r.sub(), *t);
        else r.skip(k & 7);
    }
    t->pts.shrink_to_fit();
    t->parts.shrink_to_fit();
    return t;
}

// ---------------------------------------------------------------- anti-aliased fill (signed area accumulation)
struct Canvas {
    int W, H;
    std::vector<uint32_t> px;
    std::vector<float> acc;
    int minx, maxx, miny, maxy;
    uint64_t segs = 0;
    Canvas(int w, int h) : W(w), H(h), px(w * h), acc(size_t(w + 2) * h) { reset(); }
    void reset() { minx = W; miny = H; maxx = maxy = -1; }
    void edge(float x0, float y0, float x1, float y1) {
        if (y0 == y1) return;
        float d = 1;
        if (y0 > y1) { std::swap(x0, x1); std::swap(y0, y1); d = -1; }
        if (y1 <= 0 || y0 >= H) return;
        float k = (x1 - x0) / (y1 - y0);
        if (y0 < 0) { x0 -= y0 * k; y0 = 0; }
        if (y1 > H) { x1 -= (y1 - H) * k; y1 = H; }
        auto lim = [&](float a, float b, float c, float e) { mono(std::clamp(a, 0.f, float(W)), b, std::clamp(c, 0.f, float(W)), e, d); };
        // split where the edge crosses the left or right side; the outer pieces run along that side
        float cut[4] = {y0, y1, y1, y1};
        int n = 1;
        if (k != 0)
            for (float b : {0.f, float(W)}) {
                float y = y0 + (b - x0) / k;
                if (y > y0 && y < y1) cut[n++] = y;
            }
        if (n == 3 && cut[1] > cut[2]) std::swap(cut[1], cut[2]);
        cut[n] = y1;
        for (int i = 0; i < n; i++) lim(x0 + (cut[i] - y0) * k, cut[i], x0 + (cut[i + 1] - y0) * k, cut[i + 1]);
    }
    void mono(float x0, float y0, float x1, float y1, float d) {
        if (y1 <= y0) return;
        segs++;
        int r0 = int(y0), r1 = std::min(H - 1, int(std::ceil(y1)) - 1);
        miny = std::min(miny, r0); maxy = std::max(maxy, r1);
        minx = std::min(minx, int(std::min(x0, x1))); maxx = std::max(maxx, int(std::max(x0, x1)) + 1);
        float k = (x1 - x0) / (y1 - y0), x = x0;
        for (int r = r0; r <= r1; r++) {
            float dy = std::min(float(r + 1), y1) - std::max(float(r), y0);
            float xn = x + k * dy, dd = d * dy;
            float a = std::min(x, xn), b = std::max(x, xn);
            a = std::clamp(a, 0.f, float(W)); b = std::clamp(b, 0.f, float(W));
            float* L = &acc[size_t(r) * (W + 2)];
            int ia = int(a), ib = int(std::ceil(b));
            if (ib <= ia + 1) {
                float m = 0.5f * (a + b) - ia;
                L[ia] += dd * (1 - m);
                L[ia + 1] += dd * m;
            } else {
                float s = 1 / (b - a), af = a - ia, a0 = 0.5f * s * (1 - af) * (1 - af);
                float bf = b - ib + 1, am = 0.5f * s * bf * bf;
                L[ia] += dd * a0;
                if (ib == ia + 2) L[ia + 1] += dd * (1 - a0 - am);
                else {
                    float a1 = s * (1.5f - af);
                    L[ia + 1] += dd * (a1 - a0);
                    for (int i = ia + 2; i < ib - 1; i++) L[i] += dd * s;
                    float a2 = a1 + (ib - ia - 3) * s;
                    L[ib - 1] += dd * (1 - a2 - am);
                }
                L[ib] += dd * am;
            }
            x = xn;
        }
    }
    void quad(float ax, float ay, float bx, float by, float hw) {
        float dx = bx - ax, dy = by - ay, l = std::sqrt(dx * dx + dy * dy);
        if (l < 1e-4f) return;
        if (std::max(ax, bx) < -hw || std::min(ax, bx) > W + hw || std::max(ay, by) < -hw || std::min(ay, by) > H + hw) return;
        float nx = -dy / l * hw, ny = dx / l * hw;
        edge(ax + nx, ay + ny, bx + nx, by + ny);
        edge(bx + nx, by + ny, bx - nx, by - ny);
        edge(bx - nx, by - ny, ax - nx, ay - ny);
        edge(ax - nx, ay - ny, ax + nx, ay + ny);
    }
    void dot(float x, float y, float r) {  // round join
        if (x < -r || y < -r || x > W + r || y > H + r) return;
        static const float C[9] = {1, .7071f, 0, -.7071f, -1, -.7071f, 0, .7071f, 1}, S[9] = {0, .7071f, 1, .7071f, 0, -.7071f, -1, -.7071f, 0};
        for (int i = 0; i < 8; i++) edge(x + r * C[i + 1], y + r * S[i + 1], x + r * C[i], y + r * S[i]);
    }
    void paint(uint32_t color) {
        int cr = color >> 16 & 255, cg = color >> 8 & 255, cb = color & 255;
        for (int y = miny; y <= maxy; y++) {
            float* L = &acc[size_t(y) * (W + 2)];
            uint32_t* o = &px[size_t(y) * W];
            float s = 0;
            int to = std::min(W + 1, maxx + 1);
            // the sum returns to zero right of the last edge of a closed shape
            for (int x = std::max(0, minx); x <= to; x++) {
                s += L[x];
                L[x] = 0;
                if (x >= W) continue;
                int a = int(std::min(std::fabs(s), 1.f) * 256.f + .5f);
                if (!a) continue;
                if (a >= 256) { o[x] = color; continue; }
                uint32_t p = o[x];
                int r = p >> 16 & 255, g = p >> 8 & 255, b = p & 255;
                o[x] = uint32_t(r + ((cr - r) * a >> 8)) << 16 | uint32_t(g + ((cg - g) * a >> 8)) << 8 | uint32_t(b + ((cb - b) * a >> 8));
            }
        }
        reset();
    }
};

// ---------------------------------------------------------------- map view
struct Map {
    PMTiles pm;
    size_t cache_limit;
    struct Item { uint64_t id; std::shared_ptr<Tile> t; };
    std::list<Item> cache;
    int loaded = 0;
    double t_read = 0, t_decode = 0;
    uint64_t used_points = 0;
    Map(const char* f, size_t limit) : pm(f), cache_limit(limit) {}
    std::shared_ptr<Tile> get(int z, uint32_t x, uint32_t y) {
        uint64_t id = PMTiles::tile_id(z, x, y);
        for (auto it = cache.begin(); it != cache.end(); ++it)
            if (it->id == id) { cache.splice(cache.begin(), cache, it); return cache.front().t; }
        double a = now_ms();
        Bytes b = pm.tile(z, x, y);
        double c = now_ms();
        auto t = decode(b);
        t_read += c - a;
        t_decode += now_ms() - c;
        loaded++;
        cache.push_front({id, t});
        while (cache.size() > cache_limit) cache.pop_back();
        return t;
    }
    size_t cache_bytes() const { size_t n = 0; for (auto& i : cache) n += i.t->bytes(); return n; }

    void draw(Canvas& cv, double lat, double lon, double zoom, int offset) {
        int tz = std::clamp(int(std::floor(zoom + 1e-6)) - offset, 0, 14);
        double n = double(1u << tz), size = 256 * std::pow(2, zoom - tz);
        double wx = (lon + 180) / 360 * n * size, la = lat * M_PI / 180;
        double wy = (1 - std::log(std::tan(la) + 1 / std::cos(la)) / M_PI) / 2 * n * size;
        double X0 = wx - cv.W / 2., Y0 = wy - cv.H / 2.;
        struct Ref { std::shared_ptr<Tile> t; float ox, oy; };
        std::vector<Ref> tiles;
        for (int ty = int(std::floor(Y0 / size)); ty <= int(std::floor((Y0 + cv.H) / size)); ty++)
            for (int tx = int(std::floor(X0 / size)); tx <= int(std::floor((X0 + cv.W) / size)); tx++)
                if (tx >= 0 && ty >= 0 && tx < n && ty < n) tiles.push_back({get(tz, tx, ty), float(tx * size - X0), float(ty * size - Y0)});
        float sc = float(size / 4096);
        std::fill(cv.px.begin(), cv.px.end(), 0xf2f0e6);
        used_points = 0;
        auto each = [&](auto pred, auto fn) {
            bool any = false;
            for (auto& r : tiles)
                for (auto& p : r.t->parts) {
                    if (!pred(p)) continue;
                    if (r.ox + p.x1 * sc < -6 || r.ox + p.x0 * sc > cv.W + 6 || r.oy + p.y1 * sc < -6 || r.oy + p.y0 * sc > cv.H + 6) continue;
                    used_points += p.count;
                    fn(p, &r.t->pts[size_t(p.start) * 2], r.ox, r.oy);
                    any = true;
                }
            return any;
        };
        auto fill = [&](Cls c, uint32_t col) {
            if (each([&](const Part& p) { return p.cls == c; }, [&](const Part& p, const int16_t* q, float ox, float oy) {
                    if ((p.x1 - p.x0) * sc < .4f && (p.y1 - p.y0) * sc < .4f) return;
                    float fx = ox + q[0] * sc, fy = oy + q[1] * sc, lx = fx, ly = fy;
                    for (uint32_t i = 1; i < p.count; i++) {
                        float x = ox + q[2 * i] * sc, y = oy + q[2 * i + 1] * sc;
                        if (i + 1 < p.count && std::fabs(x - lx) + std::fabs(y - ly) < .4f) continue;
                        cv.edge(lx, ly, x, y);
                        lx = x; ly = y;
                    }
                    cv.edge(lx, ly, fx, fy);
                })) cv.paint(col);
        };
        // Tiles overlap a little at their borders: cut lines there, or the overlap would be drawn twice.
        auto segment = [&](float ax, float ay, float bx, float by, float hw, float ox, float oy) {
            float dx = bx - ax, dy = by - ay, a = 0, b = 1, ex = ox + float(size), ey = oy + float(size);
            for (auto [d, lo, hi] : {std::array<float, 3>{dx, ox - ax, ex - ax}, std::array<float, 3>{dy, oy - ay, ey - ay}}) {
                if (d == 0) { if (lo > 0 || hi <= 0) return; continue; }
                float u = lo / d, v = hi / d;
                if (u > v) std::swap(u, v);
                a = std::max(a, u); b = std::min(b, v);
            }
            if (a < b) cv.quad(ax + dx * a, ay + dy * a, ax + dx * b, ay + dy * b, hw);
        };
        auto line = [&](auto pred, uint32_t col, float w, float on = 0, float off = 0, float phase = 0) {
            float hw = w / 2;
            if (each(pred, [&](const Part& p, const int16_t* q, float ox, float oy) {
                    float lx = ox + q[0] * sc, ly = oy + q[1] * sc, pos = std::fmod(phase + 100 * (on + off), on + off + 1e-9f);
                    for (uint32_t i = 1; i < p.count; i++) {
                        float x = ox + q[2 * i] * sc, y = oy + q[2 * i + 1] * sc, dx = x - lx, dy = y - ly;
                        float l2 = dx * dx + dy * dy;
                        if (i + 1 < p.count && l2 < .5f) continue;  // points closer than 0.7 pixel
                        if (off <= 0) {
                            segment(lx, ly, x, y, hw, ox, oy);
                            if (w >= 2 && i + 1 < p.count && x >= ox && y >= oy && x < ox + size && y < oy + size) cv.dot(x, y, hw);
                        } else {
                            float l = std::sqrt(l2), a = 0;
                            bool vis = std::max(lx, x) > -5 && std::min(lx, x) < cv.W + 5 && std::max(ly, y) > -5 && std::min(ly, y) < cv.H + 5;
                            if (!vis) pos = std::fmod(pos + l, on + off);
                            else while (a < l) {
                                float step = std::min((pos < on ? on : on + off) - pos, l - a);
                                if (step < 1e-3f) step = 1e-3f;
                                if (pos < on) segment(lx + dx * a / l, ly + dy * a / l, lx + dx * (a + step) / l, ly + dy * (a + step) / l, hw, ox, oy);
                                a += step;
                                pos += step;
                                if (pos >= on + off - 1e-3f) pos = 0;
                            }
                        }
                        lx = x; ly = y;
                    }
                })) cv.paint(col);
        };
        auto is = [](Cls c) { return [c](const Part& p) { return p.cls == c; }; };
        fill(BARREN, 0xebe6db); fill(URBAN, 0xe6e0db); fill(GRASS, 0xe6f0d1); fill(FOREST, 0xcce3b8); fill(WATER, 0x9ec9ed);
        if (zoom >= 13) line(is(CONTOUR), 0xd6b896, .8f);
        line(is(CONTOUR5), 0xc2996b, 1);
        line(is(STREAM), 0x73abe0, 1);
        if (zoom >= 14.5) fill(BUILDING, 0xc7bdb3);
        float g = float(std::clamp((zoom - 10) / 4, .35, 1.4));
        line(is(RAIL), 0x707070, 1);
        if (zoom >= 13) line(is(PATH), 0x735947, 1, 3, 2);
        if (zoom >= 12) { line(is(MINOR), 0x8c8073, 2 * g + 1); }
        line(is(MAJOR), 0x8c8073, 3 * g + 1); line(is(HIGHWAY), 0x8c8073, 4 * g + 1);
        if (zoom >= 12) line(is(MINOR), 0xffffff, 2 * g);
        line(is(MAJOR), 0xf2b859, 3 * g); line(is(HIGHWAY), 0xe07359, 4 * g);
        line(is(HIKE), 0xffffff, 4);
        for (int c = 0; c < 5; c++) {
            line([&](const Part& p) { return p.cls == HIKE && p.n == 1 && p.color == c; }, MARKS[c], 2.4f);
            for (int k = 2; k <= 4; k++)
                for (int i = 0; i < k; i++)
                    line([&](const Part& p) { return p.cls == HIKE && std::min<int>(p.n, 4) == k && p.i == i && p.color == c; }, MARKS[c], 2.4f, 7, 7.f * (k - 1), -7.f * i);
        }
    }
};

static long status_kb(const char* key) {
    FILE* f = fopen("/proc/self/status", "r");
    char l[256];
    long v = -1;
    while (f && fgets(l, sizeof l, f))
        if (!strncmp(l, key, strlen(key))) v = atol(l + strlen(key) + 1);
    if (f) fclose(f);
    return v;
}
static double median(std::vector<double> v) { std::sort(v.begin(), v.end()); return v[v.size() / 2]; }

int main(int argc, char** argv) try {
    if (argc < 2) { fprintf(stderr, "usage: map_bench MAP.pmtiles [--out DIR] [--budget SECONDS]\n"); return 2; }
    std::string out;
    double budget = 50;
    for (int i = 2; i + 1 < argc; i += 2) {
        if (!strcmp(argv[i], "--out")) out = argv[i + 1];
        else if (!strcmp(argv[i], "--budget")) budget = atof(argv[i + 1]);
    }
    struct V { const char* name; double lat, lon, zoom; };
    const V views[] = {{"Snezka", 50.7360, 15.7398, 11}, {"Snezka", 50.7360, 15.7398, 12}, {"Snezka", 50.7360, 15.7398, 13},
                       {"Snezka", 50.7360, 15.7398, 14}, {"Snezka", 50.7360, 15.7398, 15}, {"Spindl", 50.7260, 15.6110, 13},
                       {"Spindl", 50.7260, 15.6110, 14}, {"Spindl", 50.7260, 15.6110, 15}, {"Spindl", 50.7260, 15.6110, 16}};
    double start = now_ms();
    Canvas cv(320, 170);
    printf("screen 320x170, RSS at start %ld kB\n", status_kb("VmRSS:"));
    printf("%-7s %4s %6s | %5s %7s %7s %7s %7s | %7s %6s | %7s %6s\n", "place", "zoom", "detail", "tiles", "read", "decode", "draw", "first", "redraw", "max", "points", "tileKB");
    for (int offset : {0, 1})
        for (auto& v : views) {
            std::vector<double> rd, de, first, warm;
            int tiles = 0;
            size_t kb = 0;
            uint64_t pts = 0;
            for (int r = 0; r < 3; r++) {
                Map m(argv[1], 12);
                double a = now_ms();
                m.draw(cv, v.lat, v.lon, v.zoom, offset);
                first.push_back(now_ms() - a);
                rd.push_back(m.t_read); de.push_back(m.t_decode);
                tiles = m.loaded; kb = m.cache_bytes() / 1024; pts = m.used_points;
                for (int k = 0; k < 4; k++) { a = now_ms(); m.draw(cv, v.lat, v.lon, v.zoom, offset); warm.push_back(now_ms() - a); }
            }
            double F = median(first), R = median(rd), D = median(de);
            printf("%-7s %4.0f %6s | %5d %7.1f %7.1f %7.1f %7.1f | %7.1f %6.1f | %7llu %6zu\n", v.name, v.zoom, offset ? "less" : "full", tiles, R, D,
                   F - R - D, F, median(warm), *std::max_element(warm.begin(), warm.end()), (unsigned long long)pts, kb);
            fflush(stdout);
            if (!out.empty()) {
                char fn[512];
                snprintf(fn, sizeof fn, "%s/%s_%02.0f_%s.ppm", out.c_str(), v.name, v.zoom, offset ? "less" : "full");
                if (FILE* f = fopen(fn, "wb")) {
                    fprintf(f, "P6 320 170 255\n");
                    for (uint32_t p : cv.px) { uint8_t c[3] = {uint8_t(p >> 16), uint8_t(p >> 8), uint8_t(p)}; fwrite(c, 1, 3, f); }
                    fclose(f);
                }
            }
            if (now_ms() - start > budget * 1000) { printf("stopped after the time budget\n"); return 1; }
        }
    // a walk: the view follows the position, one redraw a second in real use
    for (int offset : {0, 1}) {
        Map m(argv[1], 12);
        std::vector<double> t;
        for (int i = 0; i < 60 && now_ms() - start < budget * 1000; i++) {
            double a = now_ms();
            m.draw(cv, 50.7260 + i * .0004, 15.6110 + i * .0012, 15, offset);
            t.push_back(now_ms() - a);
        }
        printf("moving view, zoom 15, detail %s: %zu frames, %d tiles, median %.1f ms, worst %.1f ms, tiles in memory %zu kB\n", offset ? "less" : "full",
               t.size(), m.loaded, median(t), *std::max_element(t.begin(), t.end()), m.cache_bytes() / 1024);
    }
    printf("peak RSS %ld kB, CPU time %.1f s, wall %.1f s\n", status_kb("VmHWM:"), double(clock()) / CLOCKS_PER_SEC, (now_ms() - start) / 1000);
    return 0;
} catch (const std::exception& e) {
    fprintf(stderr, "error: %s\n", e.what());
    return 1;
}
