<?php
declare(strict_types=1);

interface Tariff
{
    public function charge(int $grams): int;
}

trait WeightBands
{
    private function extraKilos(int $grams): int
    {
        return $grams <= 1000 ? 0 : (int)(($grams - 1) / 1000);
    }
}

abstract class Parcel implements Tariff
{
    use WeightBands;

    public function __construct(protected int $base) {}

    public function charge(int $grams): int
    {
        return $this->base + 200 * $this->extraKilos($grams);
    }
}

final class Express extends Parcel
{
    public function charge(int $grams): int
    {
        return parent::charge($grams) + 500;
    }
}

function freight(array $data): array
{
    $base = go_zone_fee($data['zone']);
    if ($base <= 0) return ['error' => 'unknown_zone'];

    $tariff = new Express($base);
    $quote = static fn(Tariff $t, int $g): int => $t->charge($g);
    $fees = [];
    $total = 0;
    foreach ($data['grams'] as $grams) {
        $fees[] = $fee = $quote($tariff, $grams);
        $total += $fee;
    }
    return ['base' => $base, 'fees' => $fees, 'total' => $total];
}

return freight($data);
