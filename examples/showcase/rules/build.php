<?php
declare(strict_types=1);

function visit(string $name, array $deps, array &$stack, array &$done): void
{
    if (isset($done[$name])) return;
    if (isset($stack[$name])) throw new Exception('cycle/' . $name);
    if (!isset($deps[$name])) throw new Exception('missing/' . $name);

    $stack[$name] = true;
    try {
        foreach ($deps[$name] as $child) {
            visit($child, $deps, $stack, $done);
        }
        // Insertion order is the build order. Share each dependency once.
        $done[$name] = true;
    } finally {
        unset($stack[$name]);
    }
}

function build(array $data): array
{
    $stack = [];
    $done = [];
    try {
        visit($data['target'], $data['deps'], $stack, $done);
        return ['order' => array_keys($done)];
    } catch (Exception $e) {
        return ['error' => $e->getMessage()];
    }
}

return build($data);
