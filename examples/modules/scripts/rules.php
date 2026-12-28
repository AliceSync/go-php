<?php
declare(strict_types=1);

enum Status: string
{
    case Ready = 'ready';
    case Hold = 'hold';
}

final class OrderRules
{
    public static function evaluate(array $orders): Generator
    {
        foreach ($orders as $order) {
            $total = go_amount($order['price'], $order['qty']);
            $status = $total >= 100 ? Status::Ready : Status::Hold;
            yield $order['id'] => [$total, $status];
        }

        return count($orders);
    }
}
