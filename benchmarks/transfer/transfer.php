<?php
declare(strict_types=1);

// Rotate four inputs to exercise branches, aliases and key order.
final class Reserve {
    private int $left = 60;
    public function adjust(int $d): int {
        $this->left -= $d;
        if ($this->left > 90) $this->left = 90;
        if ($this->left < 5) $this->left = 0;
        return $this->left;
    }
}
function balances(array $changes): int {
    $reserve = new Reserve;
    $states = [];
    foreach ($changes as $d) $states[] = $reserve->adjust($d);
    return $states[0] * 10000 + $states[31] * 100 + $states[95];
}
function pickBins(array $bins): int {
    uasort($bins, static fn(array $a, array $b): int =>
        ($b['tier'] <=> $a['tier']) ?: ($a['aisle'] <=> $b['aisle']));
    $bins = array_values($bins);
    return $bins[0]['id'] * 10000 + $bins[4]['id'] * 100 + $bins[14]['id'];
}
function bookTotals(array $changes): int {
    $debits = 0;
    $credits = 0;
    foreach ($changes as $n) {
        if ($n < 0) $debits -= $n;
        if ($n > 0) $credits += $n;
    }
    return $debits * 10000 + $credits;
}
function adjustFees(array $changes): int {
    $offset = $changes[0];
    $fee = static fn(int $value): int => $value > $offset ? 3 * ($value - $offset) : 0;
    $total = 0;
    foreach ($changes as $n) $total += $fee($n);
    return $total;
}
enum AccessLevel: int {
    case Denied = 0;
    case Read = 1;
    case Write = 2;
}
function effectiveAccess(array $bins): int {
    $sum = 0;
    foreach ($bins as $bin) {
        $level = match ($bin['tier']) {
            1, 2 => AccessLevel::Read,
            3 => AccessLevel::Write,
            default => AccessLevel::Denied
        };
        $sum += $level->value * ($bin['id'] + 1);
    }
    return $sum;
}
function replaceOutliers(array $changes): int {
    $last = 0;
    $sum = 0;
    foreach ($changes as &$n) {
        if ($n < -12 || $n > 15) $n = $last;
        $last = $n;
        $sum += $n;
    }
    unset($n);
    return $sum + 11 * $changes[7] + 31 * $changes[69];
}
function checkOrder(array $changes): int {
    $sum = 0;
    try {
        foreach ($changes as $i => $n) {
            if ($i > 30 && $n < -14) throw new Exception('range');
            $sum += $n;
        }
    } catch (Exception $ex) {
        $sum = $sum * 101 + $i;
    } finally {
        $sum += 5;
    }
    return $sum;
}
function availableBins(array $bins): Generator {
    foreach ($bins as $bin) {
        if ($bin['tier'] > 0) yield $bin['id'] => $bin['tier'];
    }
}
function firstPage(array $bins): int {
    $score = 0;
    $left = 12;
    foreach (availableBins($bins) as $id => $tier) {
        $score += $id * $tier;
        if (--$left === 0) break;
    }
    return $score;
}

function transferInputs(int $seed): array {
    $changes = [];
    for ($i = 0; $i < 96; ++$i) {
        $changes[] = ($i * 29 + $i * $i + $seed * 13 + 3) % 43 - 21;
    }
    $labels = ['02','10','2','08','8','11','3','1e1','1'];
    $bins = [];
    for ($i = 0; $i < 40; ++$i) {
        $bins['slot'.$i] = [
            'id' => $i,
            'tier' => ($i * 7 + $seed * 3) % 4,
            'aisle' => $labels[($i * 13 + $seed * 7) % 9]
        ];
    }
    return [$changes, $bins];
}
