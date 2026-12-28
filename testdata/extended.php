<?php
declare(strict_types=1);

// Arguments come from the caller and can change between invocations.
function rangeSum(int $n): int {
    $sum = 11;
    for ($i = -17; $i <= $n; ++$i) {
        $sum += $i;
    }
    return $sum;
}

function transformSum(int $n): int {
    $total = 0;
    for ($i = 0; $i < $n; $i++) {
        $total += ($i * 37 + 9) % 997;
    }
    return $total;
}

function totalItems(array $items): int {
    $total = 0;
    foreach ($items as $key => $item) {
        $total += $item;
    }
    return $total + $key;
}

function orderedItems(array $items): int {
    sort($items);
    return $items[0] + $items[511] + $items[1023];
}

function mapItems(array $items): int {
    $out = [];
    foreach ($items as $item) {
        $out[] = ($item * 5 + 3) % 163;
    }
    sort($out);
    return $out[1] + $out[767] + $out[1021];
}

function numbers(int $n): Generator {
    for ($i = 1; $i <= $n; ++$i) {
        yield $i * 3 + 1;
    }
    return $n;
}

function totalStream(int $n): int {
    $sum = 0;
    foreach (numbers($n) as $number) {
        $sum += $number;
    }
    return $sum;
}

// Include object dispatch, non-linear control flow, strings, and a short
// call so the report shows where dispatch and host overhead still matter.
final class Tariff {
    public function __construct(private int $rate) {}
    public function apply(int $x): int {
        return $x * $this->rate + 1;
    }
}

function bills(array $items): int {
    $t = new Tariff(4);
    $cost = 0;
    foreach ($items as $item) {
        $cost += $t->apply($item);
    }
    return $cost;
}

function branchSum(array $items): int {
    $score = 0;
    foreach ($items as $item) {
        if ($item % 3 == 0) {
            $score += $item;
        } elseif ($item > 500) {
            $score -= 3;
        }
    }
    return $score;
}

function labels(int $n): int {
    $s = "";
    for ($i = 0; $i < $n; ++$i) {
        $s .= "row-" . $i . "|";
    }
    return strlen($s);
}

function price(int $x): int {
    return $x * 3 + 2;
}
