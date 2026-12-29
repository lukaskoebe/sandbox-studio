// bench draws a scrolling picture at 60 frames a second, with the time in its top-left corner as 32
// black and white squares, so that whoever sees a frame knows when it was drawn. A mouse press turns
// one square over at once. A negative number of
// pixels moves columns of the picture against each other. usage: bench <width> <height> <picture.bgrx> <picture height> <pixels per frame>
#include <X11/Xlib.h>
#include <X11/Xutil.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <time.h>

#define CELL 16
static uint32_t now_ms(void) {
  struct timespec t;
  clock_gettime(CLOCK_REALTIME, &t);
  return (uint32_t)(((uint64_t)t.tv_sec * 1000 + t.tv_nsec / 1000000) & 0xffffff);
}
int main(int c, char **v) {
  int w = atoi(v[1]), h = atoi(v[2]), ph = atoi(v[4]), step = atoi(v[5]);
  size_t n = (size_t)w * ph * 4;
  char *px = malloc(n);
  FILE *f = fopen(v[3], "rb");
  if (!f || fread(px, 1, n, f) != n) return 2;
  Display *d = XOpenDisplay(0);
  if (!d) return 3;
  int s = DefaultScreen(d);
  Visual *vis = DefaultVisual(d, s);
  int depth = DefaultDepth(d, s);
  XSetWindowAttributes a = {.override_redirect = 1, .event_mask = ButtonPressMask | ExposureMask};
  Window win = XCreateWindow(d, RootWindow(d, s), 0, 0, w, h, 0, depth, InputOutput, vis, CWOverrideRedirect | CWEventMask, &a);
  XMapRaised(d, win);
  GC gc = XCreateGC(d, win, 0, 0);
  XSetGraphicsExposures(d, gc, 0);
  Pixmap pic = XCreatePixmap(d, win, w, ph, depth), back = XCreatePixmap(d, win, w, h, depth);
  for (int y = 0; y < ph; y += 64) {
    int r = ph - y < 64 ? ph - y : 64;
    XImage *im = XCreateImage(d, vis, depth, ZPixmap, 0, px + (size_t)y * w * 4, w, r, 32, w * 4);
    XPutImage(d, pic, gc, im, 0, 0, 0, y, w, r);
    im->data = 0;
    XDestroyImage(im);
  }
  XSync(d, 0);
  uint32_t clicked = 0, frames = 0, first = now_ms();
  int off = 0, dir = 1, dirty = 1;
  struct timespec next;
  clock_gettime(CLOCK_MONOTONIC, &next);
  for (;;) {
    while (XPending(d)) {
      XEvent e;
      XNextEvent(d, &e);
      if (e.type == ButtonPress) clicked ^= 1, dirty = 1;
      if (e.type == Expose) dirty = 1;
    }
    if (step || dirty) {
      off += dir * (step > 0 ? step : 0);
      if (off < 0 || off > ph - h) dir = -dir, off += 2 * dir * step;
      if (step < 0) { // busy: twelve columns, each at a speed and in a direction of its own
        for (int i = 0, cw = (w + 11) / 12; i < 12; i++) {
          int span = ph - h, at = (int)((uint64_t)(frames + 1) * (3 + i * 2) % (2 * span));
          at = at > span ? 2 * span - at : at;
          XCopyArea(d, pic, back, gc, i * cw, i % 2 ? span - at : at, cw, h, i * cw, 0);
        }
      } else {
        XCopyArea(d, pic, back, gc, 0, off, w, h, 0, 0);
      }
      uint32_t code = 0xA0000000u | clicked << 24 | now_ms();
      for (int i = 0; i < 32; i++) {
        XSetForeground(d, gc, code >> (31 - i) & 1 ? 0xffffff : 0);
        XFillRectangle(d, back, gc, i * CELL, 0, CELL, CELL);
      }
      XCopyArea(d, back, win, gc, 0, 0, w, h, 0, 0);
      XSync(d, 0);
      dirty = 0;
      if (++frames % 300 == 0) {
        uint32_t t = now_ms();
        fprintf(stderr, "drew %.1f frames/s\n", 300000.0 / ((t - first) & 0xffffff));
        first = t;
      }
    }
    // A still picture waits for a press in steps of 2 ms; a moving one for its next frame.
    next.tv_nsec += step ? 16666667 : 2000000;
    if (next.tv_nsec >= 1000000000) next.tv_nsec -= 1000000000, next.tv_sec++;
    struct timespec t;
    clock_gettime(CLOCK_MONOTONIC, &t);
    if (t.tv_sec > next.tv_sec || (t.tv_sec == next.tv_sec && t.tv_nsec > next.tv_nsec)) next = t;
    else clock_nanosleep(CLOCK_MONOTONIC, TIMER_ABSTIME, &next, 0);
  }
}
