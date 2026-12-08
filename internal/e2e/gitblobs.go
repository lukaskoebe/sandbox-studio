//go:build e2e

package e2e

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
)

// cartIndexed is web/src/checkout/cart.ts as the index has it, and cartWorking as the working
// tree does: a change not staged whose hunks are far apart, which names both versions by whole
// object IDs as the guest's git diff --full-index does, so its diff expands the lines between.
const cartIndexed = `import type { Coupon } from "./coupon"

// A cart holds what a shopper picked, until checkout.
export type Item = {
  sku: string
  name: string
  price: number
  quantity: number
}

export type Cart = {
  items: Item[]
  subtotal: number
  discount?: number
  coupon?: Coupon
}

export function emptyCart(): Cart {
  return { items: [], subtotal: 0 }
}

// Adds an item, or more of one already in the cart.
export function addItem(cart: Cart, item: Item): Cart {
  const items = cart.items.some((i) => i.sku === item.sku)
    ? cart.items.map((i) =>
        i.sku === item.sku ? { ...i, quantity: i.quantity + item.quantity } : i
      )
    : [...cart.items, item]
  return { ...cart, items, subtotal: total(items) }
}

export function removeItem(cart: Cart, sku: string): Cart {
  const items = cart.items.filter((i) => i.sku !== sku)
  return { ...cart, items, subtotal: total(items) }
}

export function setQuantity(cart: Cart, sku: string, quantity: number): Cart {
  if (quantity <= 0) return removeItem(cart, sku)
  const items = cart.items.map((i) => (i.sku === sku ? { ...i, quantity } : i))
  return { ...cart, items, subtotal: total(items) }
}

export function itemCount(cart: Cart): number {
  return cart.items.reduce((n, i) => n + i.quantity, 0)
}

export function isEmpty(cart: Cart): boolean {
  return cart.items.length === 0
}

export function hasItem(cart: Cart, sku: string): boolean {
  return cart.items.some((i) => i.sku === sku)
}

export function itemOf(cart: Cart, sku: string): Item | undefined {
  return cart.items.find((i) => i.sku === sku)
}

export function skus(cart: Cart): string[] {
  return cart.items.map((i) => i.sku)
}

export function clear(cart: Cart): Cart {
  return { ...cart, items: [], subtotal: 0, discount: undefined }
}

export function withCoupon(cart: Cart, coupon: Coupon): Cart {
  return { ...cart, coupon }
}

export function withoutCoupon(cart: Cart): Cart {
  return { ...cart, coupon: undefined, discount: undefined }
}

export function payable(cart: Cart): number {
  return Math.max(0, cart.subtotal - (cart.discount ?? 0))
}

export function isFree(cart: Cart): boolean {
  return payable(cart) === 0
}

function total(items: Item[]): number {
  return items.reduce((sum, i) => sum + i.price * i.quantity, 0)
}
`

var cartWorking = strings.NewReplacer(
	"// Adds an item, or more of one already in the cart.\nexport function addItem(cart: Cart, item: Item): Cart {\n",
	"// Adds an item, or more of one already in the cart; a quantity under 1 adds none.\nexport function addItem(cart: Cart, item: Item): Cart {\n  if (item.quantity < 1) return cart\n",
	"  return Math.max(0, cart.subtotal - (cart.discount ?? 0))\n",
	"  const discount = Math.min(cart.discount ?? 0, cart.subtotal)\n  return cart.subtotal - discount\n",
).Replace(cartIndexed)

var cartChange = agentproto.GitChange{Path: "web/src/checkout/cart.ts", Area: agentproto.GitUnstaged, Status: "modified", Added: 3, Removed: 2}

// The hunks' blank context lines are written empty here and get their space back below, as editors
// strip trailing spaces.
var cartDiff = "diff --git a/web/src/checkout/cart.ts b/web/src/checkout/cart.ts\n" +
	"index " + objectID(cartIndexed) + ".." + objectID(cartWorking) + " 100644\n" + strings.ReplaceAll(`--- a/web/src/checkout/cart.ts
+++ b/web/src/checkout/cart.ts
@@ -19,8 +19,9 @@ export type Cart = {
   return { items: [], subtotal: 0 }
 }

-// Adds an item, or more of one already in the cart.
+// Adds an item, or more of one already in the cart; a quantity under 1 adds none.
 export function addItem(cart: Cart, item: Item): Cart {
+  if (item.quantity < 1) return cart
   const items = cart.items.some((i) => i.sku === item.sku)
     ? cart.items.map((i) =>
         i.sku === item.sku ? { ...i, quantity: i.quantity + item.quantity } : i
@@ -73,7 +74,8 @@ export function withoutCoupon(cart: Cart): Cart {
 }

 export function payable(cart: Cart): number {
-  return Math.max(0, cart.subtotal - (cart.discount ?? 0))
+  const discount = Math.min(cart.discount ?? 0, cart.subtotal)
+  return cart.subtotal - discount
 }

 export function isFree(cart: Cart): boolean {
`, "\n\n", "\n \n")

// gitBlobs are the versions the fake repository's diffs name by object ID.
var gitBlobs = map[string]string{
	objectID(cartIndexed): cartIndexed,
	objectID(cartWorking): cartWorking,
}

// gitBlob answers a FilesGitBlob request as the guest does (guest/gitblob.go), from gitBlobs.
func gitBlob(req agentproto.FilesRequest) (agentproto.FilesReply, error) {
	if !agentproto.IsObjectID(req.Blob) {
		return agentproto.FilesReply{}, errors.New("not an object ID")
	}
	data, ok := gitBlobs[req.Blob]
	if !ok {
		return agentproto.FilesReply{}, errors.New("this version of the file is gone: it changed since the diff")
	}
	return readReply(data), nil
}

// objectID is git's SHA-1 ID of a file with content data.
func objectID(data string) string {
	sum := sha1.Sum([]byte("blob " + strconv.Itoa(len(data)) + "\x00" + data))
	return hex.EncodeToString(sum[:])
}
