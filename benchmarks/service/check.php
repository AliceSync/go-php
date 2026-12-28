<?php
declare(strict_types=1);

// Optional correctness check. Stand in for the fixed, pure Go callback.
function go_amount(int $unit, int $qty): int {
    return $unit * $qty;
}

$expected = [[48,45,40,37],[148,143,140,135],[246,243,238,235],[349,346,341,338]];
foreach ($expected as $seed => $ids) {
    $orders = [];
    for ($i = 0; $i < 16; ++$i) {
        $n = ($i + 3 * $seed) % 8;
        $orders[] = [
            'id' => 100 * $seed + 50 - $i,
            'unit' => 12 + 3 * $n,
            'qty' => 1 + $n % 4
        ];
    }
    $actual = require __DIR__ . '/entry.php';
    if ($actual !== $ids) {
        throw new Exception('ranking mismatch');
    }
    echo $seed, ' ', implode(',', $actual), "\n";
}
echo "PASS\n";
