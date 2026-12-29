<?php
declare(strict_types=1);

final class ParcelRate extends Shipping\BaseRate
{
    public function quote(string $zone): int
    {
        return $this->applyMinimum(go_carrier_fee($zone));
    }
}
