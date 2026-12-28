<?php
declare(strict_types=1);

enum Band: int {
    case Standard = 0;
    case Priority = 1;
}

final class OrderList {
    private static function classify(array $orders): Generator {
        foreach ($orders as $i => $order) {
            $amount = go_amount($order['unit'], $order['qty']);
            $band = $amount >= 45 ? Band::Priority : Band::Standard;
            yield $i => ['id' => $order['id'], 'band' => $band->value, 'amount' => $amount];
        }
    }

    public static function firstFour(array $orders): array {
        $rows = [];
        foreach (self::classify($orders) as $row) {
            $rows[] = $row;
        }
        usort($rows, static fn(array $a, array $b): int =>
            ($b['band'] <=> $a['band']) ?: ($a['amount'] <=> $b['amount']));
        return [$rows[0]['id'], $rows[1]['id'], $rows[2]['id'], $rows[3]['id']];
    }
}
