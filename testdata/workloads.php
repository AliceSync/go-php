<?php
declare(strict_types=1);

function sum10000(): int
{
    $sum = 0;
    for ($i = 0; $i < 10000; ++$i) {
        $sum += $i;
    }
    return $sum;
}

function sort256(): int
{
    $a = [];
    for ($i = 0; $i < 256; ++$i) {
        $a[] = ($i * 47 + 7) % 256;
    }
    sort($a);
    return $a[0] + 3 * $a[127] + $a[255];
}

enum Weight: int
{
    case Even = 2;
    case Odd = 1;
}

function weights(): Generator
{
    for ($i = 0; $i < 256; ++$i) {
        yield ($i % 2 == 0) ? Weight::Even : Weight::Odd;
    }
}

function stream256(): int
{
    $sum = 0;
    foreach (weights() as $weight) {
        $sum += $weight->value;
    }
    return $sum;
}
