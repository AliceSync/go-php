<?php
declare(strict_types=1);

// First evaluated after the initial interpreter freeze. Four inputs per
// workload, prepared outside the timer. Included in subsequent rechecks.
function scenarioRows(int $seed): array {
    $rows = [];
    $status = ['sent', 'new', 'void', 'sent', 'hold'];
    for ($i = 0; $i < 32; ++$i) {
        $rows[] = [
            'id' => 100 * $seed + $i,
            'team' => ($i * 13 + $seed) % 7,
            'start' => ($i * 23 + $seed * $i * 5) % 241,
            'duration' => 1 + ($seed + $i * 5) % 12,
            'units' => 1 + ($i * 7 + $seed) % 9,
            'rate' => 19 + ($i * 13 + $seed * 31) % 117,
            'status' => $status[($i * 3 + $seed) % 5],
        ];
    }
    return $rows;
}

final class PriceList {
    public function __construct(private int $threshold) {}

    public function amount(array $line): int {
        if ($line['status'] === 'void') return 0;
        $n = $line['units'];
        $rate = $line['rate'];
        if ($n >= $this->threshold) $rate -= 5;
        return $n * $rate;
    }
}
function billBatch(array $rows): int {
    $prices = new PriceList(6);
    $total = 0;
    foreach ($rows as $row) $total += $prices->amount($row);
    return $total;
}

function coveredMinutes(array $rows): int {
    usort($rows, static fn($a, $b) => $a['start'] <=> $b['start']);
    $until = 0;
    $minutes = 0;
    foreach ($rows as $row) {
        $start = $row['start'];
        $end = $start + $row['duration'];
        if ($end <= $until) continue;
        $minutes += $end - ($start > $until ? $start : $until);
        $until = $end;
    }
    return $minutes;
}

function teamBacklog(array $rows): int {
    $byTeam = [];
    foreach ($rows as $row) {
        $multiplier = match ($row['status']) {
            'new' => 1, 'hold' => 2, default => 0,
        };
        $team = $row['team'];
        $byTeam[$team] = ($byTeam[$team] ?? 0) + $multiplier * $row['units'];
    }
    $score = 0;
    foreach ($byTeam as $team => $open) $score += ($team + 1) * $open;
    return $score;
}

function pendingJobs(array $rows): Generator {
    foreach ($rows as $row) {
        if ($row['status'] !== 'new' && $row['status'] !== 'hold') continue;
        yield $row['id'] => $row['units'];
    }
}
function dispatchWindow(array $rows): int {
    $free = 27;
    $score = 0;
    foreach (pendingJobs($rows) as $id => $units) {
        if ($units > $free) break;
        $score += $id * $units;
        $free -= $units;
    }
    return $score + $free;
}

function receiptBytes(array $rows): int {
    $report = "receipts\n";
    foreach ($rows as $row) {
        if ($row['status'] !== 'sent') continue;
        $amount = $row['rate'] * $row['units'];
        $report .= $row['id'] . ',' . $row['team'] . ',' . $amount . "\n";
    }
    return strlen($report);
}
