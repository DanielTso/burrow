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
cat > "$D/shop/internal/cart/total.go" <<'GO'
package cart

// Total adds up the prices of the items in the cart.
func Total(prices []int) int {
	sum := 0
	for i := 1; i < len(prices); i++ {
		sum += prices[i]
	}
	return sum
}
GO
