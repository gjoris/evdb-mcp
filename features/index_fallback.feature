@issue-5
Feature: Model index survives a blocked live site
  So that find_model keeps working while EV Database blocks us
  The index falls back to the newest Wayback Machine copy of the home page

  Scenario: find_model with an empty cache and a blocked site
    Given the EV Database site blocks every request
    And the Wayback Machine has archived copies
    When I call "find_model" with {"query": "EX30 extended range"}
    Then the result field "results.0.id" is 1910
    And the result field "index_source" is "wayback"

  Scenario: find_model reports the live index normally
    Given the EV Database site serves its pages
    When I call "find_model" with {"query": "ioniq 6 long range"}
    Then the result field "results.0.id" is 1718
    And the result field "index_source" is "ev-database.org"

  Scenario: get_specs by id needs the index and uses the archived one
    Given the EV Database site blocks every request
    And the Wayback Machine has archived copies
    When I call "get_specs" with {"car": "1106"}
    Then the result field "real_range_combined_cold_km" is 200
    And the result field "source" is "wayback"
