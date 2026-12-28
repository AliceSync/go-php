<?php
declare(strict_types=1);

function reserve(array $stock, array $lines): array
{
    // The caller only replaces its stock after the entire order succeeds.
    foreach ($lines as [$sku, $qty]) {
        if ($qty <= 0 || ($stock[$sku] ?? 0) < $qty) {
            throw new Exception($sku);
        }
        $stock[$sku] -= $qty;
    }
    return $stock;
}

function stock(array $data): array
{
    $left = $data['initial'];
    $accepted = [];
    $rejected = [];
    foreach ($data['orders'] as [$id, $lines]) {
        try {
            $left = reserve($left, $lines);
            $accepted[] = $id;
        } catch (Exception $e) {
            $rejected[] = [$id, $e->getMessage()];
        }
    }

    $balances = [];
    foreach ($left as $sku => $qty) {
        $balances[] = [$sku, $qty];
    }
    return ['accepted' => $accepted, 'rejected' => $rejected, 'balances' => $balances];
}

return stock($data);
