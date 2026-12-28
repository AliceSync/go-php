<?php
declare(strict_types=1);

// Application cases added after the initial 19. Also used for profiling.
function groupedTotals(array $rows): int {
    $totals = [];
    foreach ($rows as $row) {
        $group = $row['group'];
        $totals[$group] = ($totals[$group] ?? 0) + $row['price'] * $row['qty'];
    }
    return $totals['north'] - $totals['west'] + count($totals);
}

enum Decision: int {
    case Accept = 1;
    case Review = 2;
    case Hold = 3;
}

final class OrderPolicy {
    public function __construct(private int $ceiling) {}

    public function review(array $rows): Generator {
        foreach ($rows as $pos => $row) {
            $value = $row['price'] * $row['qty'];
            $state = match (true) {
                !$row['active'] => Decision::Hold,
                $value > $this->ceiling => Decision::Review,
                default => Decision::Accept,
            };
            yield $pos => [$value, $state];
        }
    }
}

function applyPolicy(array $rows): int {
    $policy = new OrderPolicy(170);
    $net = 0;
    foreach ($policy->review($rows) as $id => [$value, $state]) {
        if ($state === Decision::Accept) {
            $net += $value;
        } else {
            $net -= $id;
        }
    }
    return $net;
}

function rankedRows(array $rows): int {
    usort($rows, fn($a, $b) => ($b['price'] * $b['qty']) <=> ($a['price'] * $a['qty']));
    return $rows[0]['price'] + $rows[11]['qty'] + $rows[30]['price'];
}

function textReport(array $rows): int {
    $text = "";
    foreach ($rows as $i => $row) {
        $state = $row['active'] ? 'yes' : 'no';
        $text .= $i . ':' . $row['group'] . ':' . $state . "\n";
    }
    return strlen($text);
}
