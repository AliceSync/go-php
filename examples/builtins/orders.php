<?php
declare(strict_types=1);

// Go provides the price table. PHP owns selection, ordering and formatting.
$billable = array_filter($lines, static fn($row) => $row['qty'] > 0);
$amounts = array_map(static function ($row) {
    $sku = strtoupper(trim($row['sku']));
    return unit_price($sku) * $row['qty'];
}, $billable);

return json_encode([
    'ids' => array_column($billable, 'id'),
    'cents' => array_sum($amounts),
], JSON_THROW_ON_ERROR);
