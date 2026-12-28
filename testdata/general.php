<?php
declare(strict_types=1);

// Broader workloads with recursion, records, float state, lookups, nested
// calls, user comparison code, and integer operations outside affine maps.
function fibonacci(int $n): int {
    if ($n <= 1) {
        return $n;
    }
    return fibonacci($n - 1) + fibonacci($n - 2);
}

function invoice(array $rows): int {
    $total = 0;
    foreach ($rows as $row) {
        if ($row['active']) {
            $total += $row['qty'] * $row['unit'];
        }
    }
    return $total;
}

function smoothing(array $items): int {
    $average = 0.0;
    foreach ($items as $v) {
        $average = $average * 0.91 + $v * 0.09;
    }
    return (int)($average * 100);
}

function lookupScore(array $items): int {
    $rate = [1 => 12, 3 => 17, 4 => 6, 9 => 5, 11 => 18];
    $total = 0;
    foreach ($items as $v) {
        $total += $rate[$v % 15] ?? 0;
    }
    return $total;
}

function groupSort(array $items): int {
    usort($items, fn($a, $b) => ($a % 7) <=> ($b % 7));
    return $items[0] + $items[67] + $items[127];
}

function bitScore(array $items): int {
    $s = 0;
    foreach ($items as $x) {
        $s += (($x ^ 59) & 127) * 6;
    }
    return $s;
}
