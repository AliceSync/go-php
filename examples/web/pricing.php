<?php
declare(strict_types=1);

// All amounts are in cents. Go supplies the validated quantities and prices.
function quote(array $order): array
{
    $subtotal = 0;
    foreach ($order['items'] as $sku => $quantity) {
        $unit = go_unit_price($sku);
        if ($unit <= 0) {
            throw new Exception('Unknown product');
        }
        $subtotal += $unit * $quantity;
    }

    $percent = match ($order['tier']) {
        'regular' => 0,
        'silver' => 5,
        'gold' => 10,
    };
    // Round half up once per order. The division has no remainder.
    $scaled = $subtotal * $percent + 50;
    $member = ($scaled - $scaled % 100) / 100;
    $promotion = match (true) {
        $subtotal >= 100000 => 12000,
        $subtotal >= 50000 => 5000,
        default => 0,
    };
    $shipping = match ($order['delivery']) {
        'standard' => $subtotal >= 29900 ? 0 : 1200,
        'express' => 2000,
    };

    return [
        'subtotal' => $subtotal,
        'member' => $member,
        'promotion' => $promotion,
        'shipping' => $shipping,
        'total' => $subtotal - $member - $promotion + $shipping,
    ];
}

return quote($input);
