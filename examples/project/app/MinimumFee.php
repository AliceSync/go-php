<?php
namespace Shipping;

trait MinimumFee
{
    protected function applyMinimum(int $fee): int
    {
        return $fee < $this->minimum ? $this->minimum : $fee;
    }
}
