<?php
declare(strict_types=1);

function ranking(array $data): array
{
    $scores = [];
    foreach ($data['rounds'] as [$team, $wins, $draws]) {
        $scores[$team] ??= [0, 0];
        $scores[$team][0] += $wins;
        $scores[$team][1] += $draws;
    }

    $arrival = array_keys($scores);
    $weight = $data['win_points'];
    $points = static fn(array $s): int => $s[0] * $weight + $s[1];

    // Keep team IDs. On equal points, prefer more wins, then arrival order.
    uasort($scores, static function ($a, $b) use ($points) {
        return ($points($b) <=> $points($a)) ?: ($b[0] <=> $a[0]);
    });

    $table = [];
    foreach ($scores as $team => $score) {
        $table[] = [$team, $points($score)];
    }
    return ['arrival' => $arrival, 'table' => $table];
}

return ranking($data);
