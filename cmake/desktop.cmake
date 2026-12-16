find_program(FN_P2P_GO go REQUIRED)
set(FN_P2P_ROOT "${CMAKE_CURRENT_LIST_DIR}/..")
if(WIN32)
  set(FN_P2P_NAME "fn-p2p.exe")
else()
  set(FN_P2P_NAME "fn-p2p")
endif()
set(FN_P2P_OUTPUT "${CMAKE_CURRENT_BINARY_DIR}/p2p/${FN_P2P_NAME}")
add_custom_target(fn_p2p_core ALL
  COMMAND "${FN_P2P_GO}" run ./tools/build -target desktop -out "${FN_P2P_OUTPUT}"
  WORKING_DIRECTORY "${FN_P2P_ROOT}"
  BYPRODUCTS "${FN_P2P_OUTPUT}"
  VERBATIM)
add_dependencies(${BINARY_NAME} fn_p2p_core)
if(WIN32)
  add_custom_command(TARGET ${BINARY_NAME} POST_BUILD
    COMMAND ${CMAKE_COMMAND} -E copy_if_different "${FN_P2P_OUTPUT}" "$<TARGET_FILE_DIR:${BINARY_NAME}>/${FN_P2P_NAME}")
endif()
install(PROGRAMS "${FN_P2P_OUTPUT}" DESTINATION "${CMAKE_INSTALL_PREFIX}" COMPONENT Runtime)
