<?php
declare(strict_types=1);

// Included in optimization measurements. The drivers cycle through
// four inputs for each operation, with all expected values checked.
function postage(int $grams): int {
    if ($grams <= 200) return 59;
    if ($grams <= 950) return 46 + ($grams - 100) * 2;
    return 1746 + ($grams - 950) * 3;
}
function stockRange(array $entries): int {
    $low = 500;
    $high = -500;
    $negative = 0;
    $total = 0;
    foreach ($entries as $n) {
        $total += $n;
        if ($n < $low) $low = $n;
        if ($high < $n) $high = $n;
        if ($n < 0) ++$negative;
    }
    return $total + ($high - $low) * $negative;
}
function dayPrices(array $entries): int {
    $cost = 120;
    foreach ($entries as $day => $n) {
        $cost += $day % 7 < 5 ? $n * 3 + 2 : $n * 4;
    }
    return $cost;
}

final class RegisterTotal {
    private int $cash = 1000;
    public function change(int $delta): int {
        $this->cash += $delta;
        if ($this->cash < 0) $this->cash = 0;
        return $this->cash;
    }
}
function cashTrace(array $entries): int {
    $register = new RegisterTotal();
    $total = 0;
    foreach ($entries as $delta) $total += $register->change($delta);
    return $total;
}
function orderValue(array $orders): int {
    $total = 0;
    foreach ($orders as $o) {
        if (!$o['live'] || $o['qty'] < 2) continue;
        $price = $o['spec']['base'] - ($o['spec']['rebate'] ?? 0);
        $total += $o['qty'] * $price;
    }
    return $total;
}
function stockTags(array $orders): int {
    $text = '';
    foreach ($orders as $o) {
        $text .= $o['code'] . '/' . $o['qty'] . ',';
    }
    return strlen($text);
}
function sortLabels(array $orders): int {
    usort($orders, static fn($a, $b) =>
        ($a['code'] <=> $b['code']) ?: ($b['qty'] <=> $a['qty']));
    return $orders[0]['id'] * 10000 + $orders[21]['id'] * 100 + $orders[47]['id'];
}

function openLines(array $orders): Generator {
    foreach ($orders as $o) {
        if ($o['live']) yield $o['id'] => $o['qty'] * $o['net'];
    }
}
function partialBasket(array $orders): int {
    $cost = 0;
    foreach (openLines($orders) as $id => $n) {
        if ($cost > 2200) break;
        $cost += $n + $id;
    }
    return $cost;
}
