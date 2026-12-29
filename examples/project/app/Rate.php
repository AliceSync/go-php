<?php
namespace Shipping;

interface Rate
{
    public function quote(string $zone): int;
}
