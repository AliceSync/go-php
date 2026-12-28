<?php
declare(strict_types=1);

final class Ranking
{
    public function __construct(public readonly int $bonus) {}

    public function top(array $rows, int $limit): array
    {
        $ranked = [];
        foreach ($rows as $row) {
            $row['score'] = go_score($row['points'], $this->bonus);
            $ranked[] = $row;
        }
        // 分数相同的条目保留输入顺序。
        usort($ranked, fn($a, $b) => $b['score'] <=> $a['score']);

        $result = [];
        foreach ($ranked as $i => $row) {
            if ($i >= $limit) break;
            $result[] = $row;
        }
        return $result;
    }
}

function label(string $name, int $score): string
{
    return "$name / $score";
}

return new Ranking($bonus);
