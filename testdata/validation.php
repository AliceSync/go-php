<?php
declare(strict_types=1);

// These initial transfer cases exposed costs in branching, array copying,
// grouping and generators. They were used during the final tuning pass.
function tierCharge(int $units): int {
    if ($units < 20) {
        return 80;
    }
    if ($units < 250) {
        return 80 + ($units - 20) * 4;
    }
    return 1000 + ($units - 250) * 2;
}

function adjustBins(array $values): int {
    for ($i = 3; $i <= 92; ++$i) {
        $values[$i] = ($values[$i] * 7 + 13) % 211;
    }
    return $values[1] + $values[20] + $values[70] + $values[95];
}

function regionCounts(array $regions): int {
    $counts = [];
    foreach ($regions as $region) {
        $counts[$region] = ($counts[$region] ?? 0) + 1;
    }
    return count($counts) * 100 + $counts[5] * 10 + $counts[13];
}

function peakWindow(array $arrivals): int {
    $recent = 0;
    $peak = 0;
    foreach ($arrivals as $hour => $parcels) {
        $recent += $parcels;
        if ($hour >= 6) {
            $recent -= $arrivals[$hour - 6];
        }
        if ($recent > $peak) {
            $peak = $recent;
        }
    }
    return $peak;
}

function sortParcels(array $packages): int {
    usort($packages, static fn(array $a, array $b): int =>
        ($a['cm'] * 2 + $a['mass']) <=> ($b['cm'] * 2 + $b['mass']));
    return $packages[0]['id'] * 10000 + $packages[47]['id'] * 100 + $packages[95]['id'];
}

function outstanding(array $packages): Generator {
    foreach ($packages as $p) {
        if (!$p['paid']) {
            yield $p['id'] => $p['mass'] + 2;
        }
    }
}
function dispatchCost(array $packages): int {
    $cost = 0;
    foreach (outstanding($packages) as $id => $weight) {
        $cost += $id % 2 === 0 ? $weight * 2 : $weight;
    }
    return $cost;
}
