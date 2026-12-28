<?php
declare(strict_types=1);

// Go passes a fixed scenario name and its data. No request path is evaluated.
[$scenario, $data] = $input;
return match ($scenario) {
    'ranking' => require 'ranking.php',
    'stream'  => require 'stream.php',
    'review'  => require 'review.php',
    'freight' => require 'freight.php',
    'build'   => require 'build.php',
    'stock'   => require 'stock.php',
};
