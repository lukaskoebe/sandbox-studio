import { expect, test } from "@playwright/test"
import {
  Gestures,
  keepOver,
  noZoom,
  zoomView,
  type GestureActions,
} from "../src/lib/touch-gestures"

// The reader of fingers on the live view, without a page: each test plays touches and compares
// what they meant.
const at = (x: number, y: number) => ({ x, y })

function surface() {
  const said: unknown[][] = []
  const on =
    (name: string) =>
    (...args: unknown[]) =>
      void said.push([name, ...args])
  const actions: GestureActions = {
    tap: on("tap"),
    slide: on("slide"),
    slideEnd: on("slideEnd"),
    hold: on("hold"),
    drag: on("drag"),
    drop: on("drop"),
    two: on("two"),
  }
  return { g: new Gestures(() => actions), said }
}

const rest = () => new Promise((r) => setTimeout(r, 550))

test("a finger that comes and goes is a tap, and two are a double tap", () => {
  const { g, said } = surface()
  g.down(1, at(5, 5))
  g.up(1, at(6, 6), 10)
  g.down(1, at(5, 5))
  g.up(1, at(5, 5), 200)
  g.down(1, at(5, 5))
  g.up(1, at(5, 5), 900)
  expect(said).toEqual([
    ["tap", at(5, 5), 1],
    ["tap", at(5, 5), 2],
    ["tap", at(5, 5), 1],
  ])
})

test("a moving finger slides, and leaves at its speed", () => {
  const { g, said } = surface()
  g.down(1, at(0, 0))
  g.move(1, at(0, 5), 1)
  g.move(1, at(0, 20), 20)
  g.move(1, at(0, 50), 40)
  g.up(1, at(0, 50), 45)
  expect(said).toEqual([
    ["slide", at(0, 20), at(0, 0)],
    ["slide", at(0, 30), at(0, 0)],
    ["slideEnd", at(0, 1.5), at(0, 0)],
  ])
})

test("a finger that rests drags", async () => {
  const { g, said } = surface()
  g.down(1, at(1, 1))
  await rest()
  g.move(1, at(4, 1), 600)
  g.up(1, at(4, 1), 610)
  expect(said).toEqual([
    ["hold", at(1, 1)],
    ["drag", at(3, 0), at(4, 1)],
    ["drop", at(4, 1)],
  ])
})

test("two fingers move and zoom, and the last one to leave does nothing", async () => {
  const { g, said } = surface()
  g.down(1, at(0, 0))
  g.down(2, at(100, 0))
  g.move(2, at(200, 0), 5)
  g.up(2, at(200, 0), 6)
  g.move(1, at(50, 50), 7)
  g.up(1, at(50, 50), 8)
  expect(said).toEqual([["two", at(50, 0), 2, at(100, 0)]])
  await rest()
  expect(said).toHaveLength(1)
})

test("a surface that went away calls nothing", async () => {
  const { g, said } = surface()
  g.down(1, at(1, 1))
  g.stop()
  await rest()
  expect(said).toEqual([])
})

test("the magnified view covers its box, and a pinch back ends it", () => {
  const size = { width: 400, height: 200 }
  const box = { width: 400, height: 600 }
  const twice = zoomView(noZoom, at(0, 0), 2, at(200, 100), size, box)
  expect(twice).toEqual({ zoom: 2, x: -200, y: 0 })
  expect(zoomView(twice, at(0, 0), 0.5, at(0, 0), size, box)).toBe(noZoom)
  expect(keepOver({ zoom: 4, x: -9999, y: -9999 }, size, box)).toEqual({
    zoom: 4,
    x: -1200,
    y: -200,
  })
})
