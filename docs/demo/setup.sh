#!/bin/sh
# Builds the throwaway project and burrow home that docs/demo/demo.tape
# records in, so the demo never shows your own chats or memory.
set -eu
D=/tmp/burrow-demo
rm -rf "$D"
mkdir -p "$D/shop/internal/cart" "$D/home"
cat > "$D/shop/go.mod" <<'MOD'
module shop

go 1.24
MOD
cat > "$D/shop/main.go" <<'GO'
package main

import (
	"fmt"

	"shop/internal/cart"
)

func main() {
	items := []cart.Item{{Name: "tea", Price: 4}, {Name: "cake", Price: 6}}
	fmt.Println("total:", cart.Discount(cart.Total(items), "SAVE10"))
}
GO
cat > "$D/shop/internal/cart/item.go" <<'GO'
package cart

// Item is one thing in the cart.
type Item struct {
	Name  string
	Price int
}
GO
cat > "$D/shop/internal/cart/discount.go" <<'GO'
package cart

// Discount takes 10% off the total for the code SAVE10.
func Discount(total int, code string) int {
	if code == "SAVE10" {
		return total * 9 / 10
	}
	return total
}
GO
cat > "$D/shop/internal/cart/total.go" <<'GO'
package cart

// Total adds up the prices of the items in the cart.
func Total(items []Item) int {
	sum := 0
	for i := 1; i < len(items); i++ {
		sum += items[i].Price
	}
	return sum
}
GO
