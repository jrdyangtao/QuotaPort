// Mimic the Objective-C message ABI, including the implicit self and _cmd.
// The independent C declaration matches Apple's nested CGRect, even though
// the purego caller has to flatten it to get correct ARM64 register assignment.
typedef unsigned long ID;
typedef struct { double x, y; } Point;
typedef struct { double width, height; } Size;
typedef struct { Point origin; Size size; } Rect;

static int valid(Rect r) {
    return r.origin.x == 17 && r.origin.y == 23 &&
           r.size.width == 1170 && r.size.height == 744;
}
ID windowInit(ID self, ID cmd, Rect frame, ID style, ID backing, _Bool defer) {
    return self == 1 && cmd == 2 && valid(frame) && style == 15 && backing == 2 && !defer;
}
ID webViewInit(ID self, ID cmd, Rect frame, ID config) {
    return self == 3 && cmd == 4 && valid(frame) && config == 0x12345;
}
