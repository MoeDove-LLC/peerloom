-- Errors and discards are stored in millionths per second from here on, no longer
-- in thousandths: one faulty frame an hour became more than three of them in the
-- longer periods, or none at all.
UPDATE rates_5m SET errors_in = errors_in * 1000, errors_out = errors_out * 1000, discards_in = discards_in * 1000, discards_out = discards_out * 1000
  WHERE errors_in > 0 OR errors_out > 0 OR discards_in > 0 OR discards_out > 0;
UPDATE rates_30m SET errors_in = errors_in * 1000, errors_out = errors_out * 1000, discards_in = discards_in * 1000, discards_out = discards_out * 1000, max_errors_in = max_errors_in * 1000, max_errors_out = max_errors_out * 1000, max_discards_in = max_discards_in * 1000, max_discards_out = max_discards_out * 1000
  WHERE max_errors_in > 0 OR max_errors_out > 0 OR max_discards_in > 0 OR max_discards_out > 0;
UPDATE rates_2h SET errors_in = errors_in * 1000, errors_out = errors_out * 1000, discards_in = discards_in * 1000, discards_out = discards_out * 1000, max_errors_in = max_errors_in * 1000, max_errors_out = max_errors_out * 1000, max_discards_in = max_discards_in * 1000, max_discards_out = max_discards_out * 1000
  WHERE max_errors_in > 0 OR max_errors_out > 0 OR max_discards_in > 0 OR max_discards_out > 0;
UPDATE rates_1d SET errors_in = errors_in * 1000, errors_out = errors_out * 1000, discards_in = discards_in * 1000, discards_out = discards_out * 1000, max_errors_in = max_errors_in * 1000, max_errors_out = max_errors_out * 1000, max_discards_in = max_discards_in * 1000, max_discards_out = max_discards_out * 1000
  WHERE max_errors_in > 0 OR max_errors_out > 0 OR max_discards_in > 0 OR max_discards_out > 0;
