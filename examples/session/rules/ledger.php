<?php
declare(strict_types=1);

namespace Billing;

final class Ledger
{
    private array $amounts = [];

    public function __construct(private readonly Tier $tier) {}

    public function add(Line $line): void
    {
        $sku = $line->sku;
        $unit = \unit_price($sku) - $this->tier->value;
        $this->amounts[$sku] = ($this->amounts[$sku] ?? 0) + $unit * $line->quantity;
    }

    public function invoice(): \Generator
    {
        $total = 0;
        foreach ($this->amounts as $sku => $cents) {
            $total += $cents;
            yield $sku => $cents;
        }
        return $total;
    }
}
