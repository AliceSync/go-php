<?php
declare(strict_types=1);

namespace Billing;

// Discount per unit, in cents. The host selects the tier.
enum Tier: int
{
    case Standard = 0;
    case Partner = 25;
}

final class Line
{
    public function __construct(
        public readonly string $sku,
        public readonly int $quantity,
    ) {
        if ($quantity < 1 || $quantity > 1000) {
            throw new \InvalidArgumentException('Invalid quantity', 1001);
        }
    }
}
