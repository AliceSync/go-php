<?php
namespace Shipping;

abstract class BaseRate implements Rate
{
    use MinimumFee;

    public function __construct(protected int $minimum) {}
}
