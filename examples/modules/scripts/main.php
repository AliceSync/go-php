<?php
declare(strict_types=1);

require_once __DIR__ . '/rules.php';

return OrderRules::evaluate($orders);
